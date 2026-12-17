package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/recurrence"
	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

type callbacks interface {
	modkit.Core
	DisabledPeriods(context.Context, int64) ([]api.DisabledPeriod, error)
	SendScheduledMail(context.Context, api.ScheduledMailRequest) error
	AutomaticIteration(context.Context, api.AutomaticIterationRequest) (api.AutomaticIterationResult, error)
}

type process struct {
	*Store
	core callbacks
	life context.Context
	// Only a single agent is serialized across a callback, never the whole store.
	agents sync.Map
}

type gate struct {
	sync.Mutex
	armed string
}

func (s *process) gate(agent string) *gate {
	g, _ := s.agents.LoadOrStore(agent, &gate{})
	return g.(*gate)
}

var errBusy = errors.New("schedule firing already in progress")
var errChanged = errors.New("schedule owner changed")

func (s *process) owner(ctx context.Context, o p.Owner) error {
	if !api.ValidAgentName(o.Agent) || !api.ValidAgentIncarnation(o.Incarnation) {
		return ErrInvalid
	}
	v, err := s.core.Agent(ctx, o.Agent)
	if err != nil {
		return err
	}
	if v.Name != o.Agent || v.Incarnation != o.Incarnation {
		return errChanged
	}
	return nil
}

// Startup only. Apply each interval and its cursor atomically. A replay after
// losing the DB commit leaves reserved effects and operator decisions intact.
func (s *process) reconcile(ctx context.Context) error {
	var after int64
	if err := s.db.QueryRow("SELECT cursor FROM reconciliation").Scan(&after); err != nil {
		return err
	}
	for {
		periods, err := s.core.DisabledPeriods(ctx, after)
		if err != nil || len(periods) == 0 {
			return err
		}
		for _, period := range periods {
			if err := s.disabled(ctx, period); err != nil {
				return err
			}
			after = period.ID
		}
	}
}

func (s *process) disabled(ctx context.Context, period api.DisabledPeriod) error {
	due, err := s.query("WHERE enabled=1 AND phase IN ('','sending') AND next_fire_at>=? AND next_fire_at<?", period.DisabledAt, period.EnabledAt)
	if err != nil {
		return err
	}
	rules, err := s.rules()
	if err != nil {
		return err
	}
	start, err := modkit.ParseStoredTime(period.DisabledAt)
	if err != nil {
		return err
	}
	end, err := modkit.ParseStoredTime(period.EnabledAt)
	if err != nil {
		return err
	}
	// Only settle attempts this interval would otherwise discard.
	holds := map[string]string{}
	for _, r := range rules {
		if r.phase != "" || !r.singleton() {
			continue
		}
		next, ok := recurrence.NextRRule(r.Text, start.Add(-time.Second), s.location)
		if !ok || next.Before(start) || !next.Before(end) {
			continue
		}
		if err := s.settleSingleton(ctx, &r); err != nil {
			return err
		}
		if r.phase == "" {
			holds[r.Revision] = modkit.FormatTime(next)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, v := range due {
		if v.Kind == "oneshot" {
			_, err = tx.Exec("UPDATE schedules SET enabled=0,phase='held' WHERE id=?", v.ID)
		} else {
			// Cron.Next is exclusive. A firing at re-enable belongs to normal recovery.
			err = advance(tx, v, end.In(s.location).Add(-time.Nanosecond))
		}
		if err != nil {
			return err
		}
	}
	for revision, at := range holds {
		if _, err := tx.Exec("UPDATE rules SET phase='held',held_at=?,attempt='',at='' WHERE revision=?", at, revision); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE reconciliation SET cursor=?", period.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *process) tick(ctx context.Context) error {
	rules, err := s.rules()
	if err != nil {
		return err
	}
	for _, r := range rules {
		if err := ctx.Err(); err != nil {
			return err
		}
		g := s.gate(r.Agent)
		if !g.TryLock() {
			continue
		}
		err := s.automatic(ctx, r, g)
		g.Unlock()
		if err != nil {
			slog.Warn("automatic iteration", "agent", r.Agent, "error", err)
		}
	}
	due, err := s.DueBefore(s.clock())
	if err != nil {
		return err
	}
	for _, v := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		g := s.gate(v.Agent)
		if !g.TryLock() {
			continue
		}
		err := s.fire(ctx, v)
		g.Unlock()
		if err != nil {
			slog.Warn("scheduled mail", "id", v.ID, "error", err)
		}
	}
	return nil
}

// A reservation is durable before dispatch. Retry the same immutable row
// after a crash, even if the core already delivered it.
func (s *process) fire(ctx context.Context, v Schedule) error {
	var phase string
	err := s.db.QueryRowContext(ctx, `UPDATE schedules SET phase=CASE phase WHEN '' THEN 'sending' ELSE phase END
 WHERE id=? AND agent=? AND incarnation=? AND enabled=1 AND next_fire_at=? AND next_fire_at<=? RETURNING phase`, v.ID, v.Agent, v.Incarnation, v.NextFireAt, modkit.FormatTime(s.clock())).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.core.SendScheduledMail(ctx, renderTemplate(v)); err != nil {
		var refusal *api.ServiceError
		if errors.As(err, &refusal) && refusal.Status >= 400 && refusal.Status < 500 && refusal.Code != "occurrence_conflict" {
			_, reset := s.db.Exec(`UPDATE schedules SET phase=CASE phase WHEN 'run' THEN 'held' ELSE '' END,enabled=(phase!='run') WHERE id=?`, v.ID)
			return errors.Join(err, reset)
		}
		return err
	}
	if phase == "run" {
		_, err = s.db.Exec("UPDATE schedules SET phase='done',enabled=0 WHERE id=?", v.ID)
		return err
	}
	return advance(s.db, v, s.clock())
}

func advance(db interface {
	Exec(string, ...any) (sql.Result, error)
}, v Schedule, now time.Time) error {
	next, enabled := v.NextFireAt, false
	if v.Kind == "cron" {
		next, enabled = NextAfter(v.Spec, now)
		if !enabled {
			return fmt.Errorf("invalid cron %q", v.Spec)
		}
	}
	_, err := db.Exec("UPDATE schedules SET next_fire_at=?,enabled=?,phase='' WHERE id=?", next, enabled, v.ID)
	return err
}
