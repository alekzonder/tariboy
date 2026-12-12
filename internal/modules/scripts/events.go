package scripts

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// Agent removal modes of the agent.removed event.
const (
	removeModeRemove = "remove"
	removeModeKeep   = "keep"
	removeModePurge  = "purge"
)

// followEvents reads agent.removed events until ctx ends, with the cursor in
// meta under events:cursor. It returns only an error of reading the cursor.
func (m *Module) followEvents(ctx context.Context, core modkit.Core, st *Store, sup *Supervisor) error {
	load := func() (int64, error) { return loadCursor(st) }
	save := func(seq int64) error { return saveCursor(st, seq) }
	handle := func(e modproto.Event) error { return m.onEvent(st, sup, e) }
	onExpired := func() error { return m.onExpired(ctx, core, st, sup) }
	return modkit.FollowEvents(ctx, core, eventTypes, load, handle, save, onExpired)
}

// restoredKey is the meta key holding the time of the last agent.import of
// agent. Restored rows keep the archive's created_at, so a removal event older
// than the restore, read after it, must not delete them.
func restoredKey(agent string) string { return "restored:" + agent }

// eventTypes are the event types the module reads.
var eventTypes = []string{modproto.EventAgentRemoved}

func loadCursor(st *Store) (int64, error) {
	value, ok, err := st.Meta(eventsCursorKey)
	if err != nil || !ok {
		return 0, err
	}
	return strconv.ParseInt(value, 10, 64)
}

func saveCursor(st *Store, seq int64) error {
	return st.SetMeta(eventsCursorKey, strconv.FormatInt(seq, 10))
}

// drainEvents catches up on the event log before the supervisor starts: it
// reads without waiting until a page is empty, handling each event and saving
// the cursor as the loop does. A cursor_expired answer runs onExpired once and
// goes on from the start of the kept log. Any other failure, an unreachable
// core included, is returned.
func (m *Module) drainEvents(ctx context.Context, core modkit.Core, st *Store, sup *Supervisor) error {
	cursor, err := loadCursor(st)
	if err != nil {
		return err
	}
	expired := false
	for {
		events, err := core.Events(ctx, cursor, eventTypes, 0)
		var ce *modkit.CoreError
		switch {
		case modkit.IsCursorExpired(err) && !expired:
			if err := m.onExpired(ctx, core, st, sup); err != nil {
				return fmt.Errorf("catch up on the event log: %w", err)
			}
			// The saved cursor 0 does not expire again when no event follows.
			expired, cursor = true, 0
			if err := saveCursor(st, cursor); err != nil {
				return err
			}
			continue
		case modkit.IsCursorExpired(err) && errors.As(err, &ce) && ce.FirstSeq > 0:
			cursor = ce.FirstSeq - 1
			if err := saveCursor(st, cursor); err != nil {
				return err
			}
			continue
		case err != nil:
			return fmt.Errorf("catch up on the event log: %w", err)
		case len(events) == 0:
			return nil
		}
		for _, e := range events {
			if err := m.onEvent(st, sup, e); err != nil {
				return fmt.Errorf("catch up on the event log: event %d: %w", e.Seq, err)
			}
			if err := saveCursor(st, e.Seq); err != nil {
				return err
			}
			cursor = e.Seq
		}
	}
}

// onEvent handles one event. The removal of an agent in mode remove or purge
// ends its active runs and deletes its rows created at or before the event,
// as the daemon's removal deleted them in its transaction; an agent created
// again under the same name after the event keeps its new rows. Mode keep
// keeps everything, as it did. Repeating an event is harmless.
func (m *Module) onEvent(st *Store, sup *Supervisor, e modproto.Event) error {
	if e.Type != modproto.EventAgentRemoved {
		return nil
	}
	name := e.Agent
	if name == "" {
		name, _ = e.Data["name"].(string)
	}
	mode, _ := e.Data["mode"].(string)
	switch mode {
	case removeModeKeep:
		return nil
	case removeModeRemove, removeModePurge:
	default:
		m.cfg.Log.Warn("agent.removed event with an unknown mode ignored", "seq", e.Seq, "agent", name, "mode", mode)
		return nil
	}
	at, err := modkit.ParseInputTime(e.TS)
	if err != nil || name == "" {
		m.cfg.Log.Warn("agent.removed event without an agent or a time ignored", "seq", e.Seq, "agent", name, "ts", e.TS)
		return nil
	}
	restored, err := restoredAfter(st, name, at)
	if err != nil {
		return err
	}
	if restored {
		m.cfg.Log.Info("agent.removed event older than a restore of the agent skipped", "seq", e.Seq, "agent", name, "ts", e.TS)
		return nil
	}
	return removeAgentRows(st, sup, name, at)
}

// restoredAfter reports whether the agent was restored (agent.import) at or
// after at: the removal the event describes happened before the restore.
func restoredAfter(st *Store, agent string, at time.Time) (bool, error) {
	value, ok, err := st.Meta(restoredKey(agent))
	if err != nil || !ok {
		return false, err
	}
	restoredAt, err := modkit.ParseStoredTime(value)
	if err != nil {
		return false, fmt.Errorf("meta %s: %w", restoredKey(agent), err)
	}
	return !at.After(restoredAt), nil
}

// onExpired runs when the event cursor is outside the kept log: removal
// events may be lost, so every agent of the module database that the core no
// longer has loses its runs and rows.
func (m *Module) onExpired(ctx context.Context, core modkit.Core, st *Store, sup *Supervisor) error {
	agents, err := core.Agents(ctx)
	if err != nil {
		return err
	}
	live := make(map[string]bool, len(agents))
	for _, a := range agents {
		live[a.Name] = true
	}
	names, err := st.agentNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		if live[name] {
			continue
		}
		m.cfg.Log.Info("removing the scripts of an agent the core no longer has", "agent", name)
		if err := removeAgentRows(st, sup, name, time.Time{}); err != nil {
			return err
		}
	}
	return nil
}

// removeAgentRows ends the agent's active runs created at or before upTo (all
// for a zero upTo) and deletes the same rows.
func removeAgentRows(st *Store, sup *Supervisor, agent string, upTo time.Time) error {
	if err := sup.CancelAgentRuns(agent, upTo); err != nil {
		return err
	}
	return st.deleteAgentRows(agent, upTo)
}

// deleteAgentRows deletes, in one transaction, the agent's definitions and
// runs created at or before upTo (all for a zero upTo) and their results,
// published or not, as the daemon's removal deleted the outbox rows of the
// agent. A result whose script and run rows are both gone (the script was
// removed before its result was sent) has no time of its own and goes too.
func (s *Store) deleteAgentRows(agent string, upTo time.Time) error {
	cutoff := ""
	if !upTo.IsZero() {
		cutoff = modkit.FormatTime(upTo)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	inScope := `(?='' OR created_at<=?)`
	if _, err := tx.Exec(`DELETE FROM script_result_outbox WHERE agent=? AND (
		run_id IN (SELECT id FROM script_runs WHERE agent=? AND `+inScope+`)
		OR script_id IN (SELECT id FROM scripts WHERE agent=? AND `+inScope+`)
		OR (run_id NOT IN (SELECT id FROM script_runs) AND script_id NOT IN (SELECT id FROM scripts)))`,
		agent, agent, cutoff, cutoff, agent, cutoff, cutoff); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM script_runs WHERE agent=? AND `+inScope, agent, cutoff, cutoff); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM scripts WHERE agent=? AND `+inScope, agent, cutoff, cutoff); err != nil {
		return err
	}
	// A removal applied after a restore ends what the restore record protects.
	if _, err := tx.Exec(`DELETE FROM meta WHERE key=?`, restoredKey(agent)); err != nil {
		return err
	}
	return tx.Commit()
}

// agentNames lists every agent with a row in the module database.
func (s *Store) agentNames() ([]string, error) {
	rows, err := s.db.Query(`SELECT agent FROM scripts UNION SELECT agent FROM script_runs UNION SELECT agent FROM script_result_outbox ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}
