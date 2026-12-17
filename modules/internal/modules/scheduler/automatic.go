package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/internal/recurrence"
	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

type timer struct {
	Rule
	phase, held, attempt, at string
}

func (r timer) singleton() bool {
	return strings.Contains(";"+r.Text+";", ";COUNT=1;")
}

// Check the original UTC attempt before a zone change can move a floating
// singleton. A durable start consumes the rule in every zone.
func (s *process) settleSingleton(ctx context.Context, r *timer) error {
	if r.phase != "" || r.attempt == "" || !r.singleton() {
		return nil
	}
	state, err := s.request(ctx, *r, "status")
	if err != nil {
		return err
	}
	if state == "armed" && r.at <= modkit.FormatTime(s.clock()) {
		return errBusy
	}
	if state == "started" {
		r.phase = "expired"
		return s.finish(*r, r.phase)
	}
	return nil
}

const timerQuery = "SELECT agent,incarnation,spec,revision,phase,held_at,attempt,at FROM rules"

func (r *timer) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&r.Agent, &r.Incarnation, &r.Text, &r.Revision, &r.phase, &r.held, &r.attempt, &r.at)
}

func (s *process) rules() ([]timer, error) {
	rows, err := s.db.Query(timerQuery + " WHERE spec<>'' AND phase IN ('','run')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []timer
	for rows.Next() {
		var r timer
		if err := r.scan(rows); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *process) request(ctx context.Context, r timer, action string) (string, error) {
	out, err := s.core.AutomaticIteration(ctx, api.AutomaticIterationRequest{Agent: r.Agent, Incarnation: r.Incarnation, Revision: r.Revision, Occurrence: r.attempt, At: r.at, Action: action})
	return out.State, err
}

func (s *process) automatic(ctx context.Context, r timer, g *gate) error {
	if r.attempt != "" && g.armed == r.attempt && r.at > modkit.FormatTime(s.clock()) {
		return nil
	}
	// A concurrent edit can supersede the scanned row before we acquire its gate.
	if err := r.scan(s.db.QueryRow(timerQuery+" WHERE revision=?", r.Revision)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if r.phase != "" && r.phase != "run" {
		return nil
	}
	now := s.clock()
	if r.attempt != "" {
		state, err := s.request(ctx, r, "status")
		if err != nil {
			return err
		}
		if state == "armed" {
			g.armed = r.attempt
			return nil
		}
		if state == "started" && r.phase == "" && r.singleton() {
			return s.finish(r, "expired")
		}
		if r.phase == "run" {
			if state == "missed" && r.at > modkit.FormatTime(now) {
				return s.arm(ctx, r, g)
			}
			phase := "held"
			if state == "started" {
				phase = "done"
			}
			return s.finish(r, phase)
		}
	}
	next, ok := recurrence.NextRRule(r.Text, now, s.location)
	if !ok {
		return s.finish(r, "expired")
	}
	r.at = modkit.FormatTime(next)
	r.attempt = r.Revision + ":" + r.at
	if _, err := s.db.Exec("UPDATE rules SET attempt=?,at=? WHERE revision=?", r.attempt, r.at, r.Revision); err != nil {
		return err
	}
	return s.arm(ctx, r, g)
}

func (s *process) arm(ctx context.Context, r timer, g *gate) error {
	state, err := s.request(ctx, r, "arm")
	if err == nil && state == "armed" {
		g.armed = r.attempt
	}
	return err
}

func (s *process) finish(r timer, phase string) error {
	_, err := s.db.Exec("UPDATE rules SET phase=?,attempt='',at='' WHERE revision=?", phase, r.Revision)
	return err
}

func (s *process) change(ctx context.Context, o p.Owner, text string) error {
	if text != "" {
		normalized, err := recurrence.NormalizeRRule(text, s.clock(), s.location)
		if err != nil {
			return modkit.Error{Status: 400, Code: "bad_schedule", Msg: err.Error()}
		}
		text = normalized
	}
	var r timer
	err := r.scan(s.db.QueryRow(timerQuery+" WHERE agent=? AND incarnation=?", o.Agent, o.Incarnation))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	g := s.gate(o.Agent)
	g.armed = ""
	if r.attempt != "" {
		if _, err := s.request(ctx, r, "cancel"); err != nil {
			return err
		}
	}
	rule, err := s.SetRule(o.Agent, o.Incarnation, text)
	if err != nil || text == "" {
		return err
	}
	return s.automatic(ctx, timer{Rule: rule}, g)
}
