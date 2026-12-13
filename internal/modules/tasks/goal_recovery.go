package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

type goalBinding struct {
	incarnation string
	after       int64
	revision    uint64
}

type goalSnapshot struct {
	epoch    tasks.GoalGeneration
	cursor   sql.NullInt64
	bindings map[string]goalBinding
}

func (s *GoalStore) snapshot(ctx context.Context) (goalSnapshot, error) {
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return goalSnapshot{}, err
	}
	defer tx.Rollback()
	return goalSnapshotTx(ctx, tx)
}

// The writer repeats this complete read, including the absence of an owner.
func goalSnapshotTx(ctx context.Context, tx *sql.Tx) (goalSnapshot, error) {
	var local goalSnapshot
	var orphan bool
	err := tx.QueryRowContext(ctx, `SELECT generation,
        (SELECT seq FROM task_event_cursor WHERE name=?),
        EXISTS(SELECT 1 FROM task_agent_goals LEFT JOIN goal_owners USING(agent) WHERE goal_owners.agent IS NULL)
        FROM goal_owner_epoch WHERE singleton=1`, iterationCursor).Scan(&local.epoch, &local.cursor, &orphan)
	if err != nil {
		return local, err
	}
	if orphan || local.epoch < 0 || local.cursor.Int64 < 0 {
		return local, errors.New("invalid private Goal state or orphan selection")
	}
	rows, err := tx.QueryContext(ctx, "SELECT agent,incarnation,event_after,applied_revision FROM goal_owners")
	if err != nil {
		return local, err
	}
	defer rows.Close()
	local.bindings = make(map[string]goalBinding)
	for rows.Next() {
		var name string
		var b goalBinding
		if err := rows.Scan(&name, &b.incarnation, &b.after, &b.revision); err != nil {
			return local, err
		}
		if !modproto.ValidAgentName(name) || !modproto.ValidAgentIncarnation(b.incarnation) || b.after < 0 {
			return local, errors.New("invalid private Goal binding")
		}
		local.bindings[name] = b
	}
	return local, rows.Err()
}

type goalSweep struct {
	local     goalSnapshot
	resume    int64
	registry  map[string]modproto.AgentView
	baselines map[string]goalBaseline
}

func (p *IterationEvents) registry(ctx context.Context) (map[string]modproto.AgentView, error) {
	views, err := p.recovery.goal.agents.Agents(ctx)
	if err != nil {
		return nil, err
	}
	if views == nil {
		return nil, errors.New("missing Goal registry")
	}
	out := make(map[string]modproto.AgentView, len(views))
	for _, v := range views {
		if _, dup := out[v.Name]; dup || !modproto.ValidAgentName(v.Name) || !modproto.ValidAgentIncarnation(v.Incarnation) || v.EventAfter < 0 {
			return nil, errors.New("invalid Goal registry")
		}
		out[v.Name] = v
	}
	return out, nil
}

// Independent registry reads allocate separate restore revision pointers.
func sameGoalView(a, b modproto.AgentView) bool {
	if a.RestoreRevision != nil && b.RestoreRevision != nil && *a.RestoreRevision == *b.RestoreRevision {
		a.RestoreRevision = b.RestoreRevision
	}
	return a == b
}

// No SQL handles or application locks survive the three remote reads.
func (p *IterationEvents) prepareSweep(ctx context.Context, after int64) (goalSweep, error) {
	var sweep goalSweep
	local, err := p.goals.snapshot(ctx)
	if err != nil {
		return sweep, err
	}
	if local.cursor.Int64 != after {
		return sweep, errIncompatibleGoalPair
	}
	before, err := p.registry(ctx)
	if err != nil {
		return sweep, err
	}
	resume := after
	baselines, scanErr := p.scanGoalBaselines(ctx, resume, before)
	if modkit.IsCursorExpired(scanErr) {
		resume, err = retentionStart(after, scanErr)
		if err != nil {
			return sweep, err
		}
		baselines, scanErr = p.scanGoalBaselines(ctx, resume, before)
	}
	final, err := p.registry(ctx)
	if err != nil {
		return sweep, err
	}
	if !maps.EqualFunc(before, final, sameGoalView) {
		return sweep, errGoalRecoveryRequired
	}
	if scanErr != nil {
		return sweep, scanErr
	}
	return goalSweep{local: local, resume: resume, registry: final, baselines: baselines}, nil
}

// Scan only pending changes after the cursor, through an explicit empty page.
// An interrupted scan never supplies a resume point.
func (p *IterationEvents) scanGoalBaselines(ctx context.Context, after int64, agents map[string]modproto.AgentView) (map[string]goalBaseline, error) {
	windows := make(map[string]*goalWindow, len(agents))
	for name, view := range agents {
		windows[name] = &goalWindow{after: view.EventAfter}
	}
	start := after
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		events, err := p.Core.Events(ctx, after, []string{modproto.EventAgentConfigChanged}, 0)
		if err != nil {
			if after != start && modkit.IsCursorExpired(err) {
				return nil, errGoalRecoveryRequired
			}
			return nil, err
		}
		if events == nil {
			return nil, errors.New("missing Goal history")
		}
		if len(events) == 0 {
			break
		}
		for _, event := range events {
			change, err := goalTransition(event)
			if err != nil || event.Seq <= after {
				return nil, errors.New("invalid retained Goal event")
			}
			after = event.Seq
			if w := windows[event.Agent]; w != nil && event.Seq > w.after {
				if err := w.append(change); err != nil {
					return nil, err
				}
			}
		}
	}
	return verifyGoalBaselines(windows, agents)
}

type goalBaseline struct {
	revision uint64
	enabled  bool
}

type goalWindow struct {
	after        int64
	before, last goalBaseline
}

func (w *goalWindow) append(change modproto.AgentConfigChanged) error {
	next := goalBaseline{change.GoalConfigRevision, change.Enabled}
	if w.last.revision == 0 {
		w.before = goalBaseline{next.revision - 1, !next.enabled}
	} else if next.revision != w.last.revision+1 || next.enabled == w.last.enabled {
		return errors.New("inconsistent retained Goal transitions")
	}
	w.last = next
	return nil
}

func verifyGoalBaselines(windows map[string]*goalWindow, agents map[string]modproto.AgentView) (map[string]goalBaseline, error) {
	out := make(map[string]goalBaseline, len(agents))
	for _, view := range agents {
		w := windows[view.Name]
		current := goalBaseline{view.GoalConfigRevision, view.GoalEnabled}
		switch {
		case w.last.revision == 0:
			out[view.Name] = current
		case w.last != current:
			return nil, errors.New("retained Goal history disagrees with registry")
		default:
			out[view.Name] = w.before
		}
	}
	return out, nil
}

// Both locks are held. Publish the resume position only after the owner
// changes and cursor commit together.
func (s goalSweep) commit(ctx context.Context, store *GoalStore, now time.Time) error {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := goalSnapshotTx(ctx, tx)
	if err != nil {
		return err
	}
	if current.cursor != s.local.cursor {
		return errIncompatibleGoalPair
	}
	if current.epoch != s.local.epoch || !maps.Equal(current.bindings, s.local.bindings) {
		return errGoalRecoveryRequired
	}
	if err := s.applyOwners(ctx, tx, now); err != nil {
		return err
	}
	if err := tasks.SaveEventCursorTx(ctx, tx, iterationCursor, s.resume); err != nil {
		return err
	}
	return tx.Commit()
}

func (s goalSweep) applyOwners(ctx context.Context, tx *sql.Tx, now time.Time) error {
	changed := false
	for name, b := range s.local.bindings {
		v, ok := s.registry[name]
		if v.RestoreRevision != nil {
			continue
		}
		if ok && b.incarnation == v.Incarnation {
			if b.after != v.EventAfter || b.revision > v.GoalConfigRevision {
				return fmt.Errorf("%w: owner %s", errIncompatibleGoalPair, name)
			}
			continue
		}
		changed = true
		if _, err := tx.ExecContext(ctx, "DELETE FROM task_agent_goals WHERE agent=?", name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM goal_owners WHERE agent=?", name); err != nil {
			return err
		}
	}
	// A new lifetime has no local selection to reset. For a continuing
	// owner repair only missed transitions before the retained window.
	// The local revision can already overlap it after a failed cursor save.
	for name, v := range s.registry {
		if v.RestoreRevision != nil {
			continue
		}
		b := s.local.bindings[name]
		baseline := s.baselines[name]
		switch {
		case b.incarnation != v.Incarnation:
			changed = true
			if _, err := tx.ExecContext(ctx, `INSERT INTO goal_owners(agent,incarnation,event_after,applied_revision) VALUES (?,?,?,?)`, name, v.Incarnation, v.EventAfter, baseline.revision); err != nil {
				return err
			}
		case b.revision < baseline.revision:
			v.GoalConfigRevision, v.GoalEnabled = baseline.revision, baseline.enabled
			if _, err := resetSelectionTx(ctx, tx, v, now); err != nil {
				return err
			}
		}
	}
	if changed {
		_, err := tx.ExecContext(ctx, "UPDATE goal_owner_epoch SET generation=generation+1 WHERE singleton=1")
		return err
	}
	return nil
}
