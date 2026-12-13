package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

type handoverAgentReader interface {
	Agents(context.Context) ([]modproto.AgentView, error)
}

type handoverCore interface {
	handoverAgentReader
	handoverSource
	HandoverDone(context.Context, string) error
}

// importHandover runs with the SDK workdir lock, before admitting any
// service work or snapshots. The same frozen source and private database
// must survive retries. The current protocol cannot prove their identity.
func (db *database) importHandover(ctx context.Context, env modkit.Env, limit int, verifyPair func(context.Context) error) error {
	core, err := modkit.NewStrictHandover(env.Core)
	if err != nil {
		return err
	}
	source := struct {
		*modkit.StrictHandover
		handoverAgentReader
	}{core, env.Core}
	return db.resumeHandover(ctx, source, limit, verifyPair)
}

type handoverState struct {
	imported, confirmed int
	ready               bool
}

func verifyHandoverPair(ctx context.Context, verifyPair func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	verified := verifyPair != nil && verifyPair(ctx) == nil
	if err := ctx.Err(); err != nil {
		return err
	}
	if !verified {
		return errors.New("cannot verify tasks handover pair")
	}
	return nil
}

func (db *database) resumeHandover(ctx context.Context, core handoverCore, limit int, verifyPair func(context.Context) error) error {
	if err := verifyHandoverPair(ctx, verifyPair); err != nil {
		return err
	}
	if limit < 1 || limit > modproto.HandoverMaxLimit {
		return errors.New("invalid tasks handover limit")
	}
	state, err := db.readHandoverState(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	// Probe the entire imported prefix before any new POST. For tables
	// we haven't imported yet the loader itself rejects a done page.
	for i, table := range handoverTables[:state.imported] {
		done, err := probeHandover(ctx, core, table)
		if err != nil {
			return err
		}
		// A crash after a successful POST but before recording it locally
		// can explain only the first pending receipt, and only once ready.
		if state.ready && i == state.confirmed {
			continue
		}
		if done != (i < state.confirmed) {
			return fmt.Errorf("inconsistent core handover receipt for %s", table)
		}
	}
	if !state.ready {
		for _, table := range handoverTables[state.imported:] {
			if err := db.loadHandoverTable(ctx, core, table, limit); err != nil {
				return err
			}
		}
	}
	if state.confirmed < len(handoverTables) {
		err := db.prepareHandoverPools(ctx, core, state.ready)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
	}
	for _, table := range handoverTables[state.confirmed:] {
		if err := db.confirmHandover(ctx, core, table); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func probeHandover(ctx context.Context, core handoverSource, table string) (bool, error) {
	target := handoverTable{name: table}
	for range handoverAttempts {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		page, err := core.Handover(ctx, table, 0, 1)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err == nil {
			if !page.Done && !target.validPage(page, 0, 1) {
				return false, fmt.Errorf("invalid handover probe for %s", table)
			}
			return page.Done, nil
		}
		if !modkit.IsHandoverRestarted(err) {
			return false, fmt.Errorf("cannot probe handover of %s", table)
		}
	}
	return false, fmt.Errorf("handover probe restarted too many times for %s", table)
}

func (db *database) confirmHandover(ctx context.Context, core handoverCore, table string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := core.HandoverDone(ctx, table)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("unconfirmed handover of %s", table)
	}
	result, err := db.writer.ExecContext(ctx, "UPDATE handover_tables SET confirmed=1 WHERE table_name=? AND confirmed=0", table)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		if n, err := result.RowsAffected(); err == nil && n == 1 {
			return nil
		}
	}
	return fmt.Errorf("cannot record handover confirmation for %s", table)
}

func (db *database) readHandoverState(ctx context.Context) (handoverState, error) {
	tx, err := db.reader.BeginTx(ctx, nil)
	if err != nil {
		return handoverState{}, errors.New("cannot read tasks handover state")
	}
	defer tx.Rollback()
	return checkHandoverState(ctx, tx)
}

func checkHandoverState(ctx context.Context, tx *sql.Tx) (handoverState, error) {
	var state handoverState
	if err := state.readMarks(ctx, tx); err != nil {
		return state, errors.New("invalid tasks handover marks")
	}
	if !checkHandoverTriggers(ctx, tx, state.ready) {
		return state, errors.New("unexpected tasks handover triggers")
	}
	var allowed string
	if state.imported < len(handoverTables) {
		allowed = handoverStagePrefix + handoverTables[state.imported]
	}
	var unexpected bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema
		WHERE lower(name) GLOB ? AND (type!='table' OR name!=?))`, handoverStagePrefix+"*", allowed).Scan(&unexpected)
	if err != nil || unexpected {
		return state, errors.New("unexpected tasks handover staging")
	}
	return state, nil
}

func (s *handoverState) readMarks(ctx context.Context, tx *sql.Tx) error {
	var count, valid int
	err := tx.QueryRowContext(ctx, "SELECT count(*),count(*) FILTER(WHERE singleton=1) FROM handover_ready").Scan(&count, &valid)
	if err != nil || count != valid {
		return errors.New("invalid readiness mark")
	}
	s.ready = count == 1
	rows, err := tx.QueryContext(ctx, "SELECT table_name,confirmed FROM handover_tables")
	if err != nil {
		return err
	}
	defer rows.Close()
	marked := make(map[string]bool)
	for rows.Next() {
		var table string
		var confirmed bool
		if err := rows.Scan(&table, &confirmed); err != nil {
			return err
		}
		marked[table] = confirmed
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, table := range handoverTables {
		confirmed, ok := marked[table]
		if !ok {
			break
		}
		if confirmed {
			if !s.ready || s.confirmed != s.imported {
				return errors.New("unexpected confirmation")
			}
			s.confirmed++
		}
		s.imported++
	}
	if s.imported != len(marked) || (s.ready && s.imported != len(handoverTables)) {
		return errors.New("unexpected import mark")
	}
	return nil
}

// SQLite stores each CREATE TRIGGER without its trailing semicolon.
// Reconstruct the embedded script in installation order to check bodies
// as well as names, without maintaining a second list of definitions.
func checkHandoverTriggers(ctx context.Context, tx *sql.Tx, ready bool) bool {
	rows, err := tx.QueryContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='trigger' ORDER BY rowid")
	if err != nil {
		return false
	}
	defer rows.Close()
	script := strings.TrimSpace(triggerSQL)
	count := 0
	for rows.Next() {
		var definition string
		if !ready || rows.Scan(&definition) != nil {
			return false
		}
		rest, ok := strings.CutPrefix(script, definition+";")
		if !ok {
			return false
		}
		script = strings.TrimSpace(rest)
		count++
	}
	return rows.Err() == nil && (!ready || (count == 8 && script == ""))
}

func (db *database) finalizeHandover(ctx context.Context, agents []modproto.AgentView) error {
	tx, err := db.writer.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("cannot finalize tasks handover")
	}
	defer tx.Rollback()
	state, err := checkHandoverState(ctx, tx)
	if err != nil || state.ready || state.imported != len(handoverTables) {
		return errors.New("incomplete tasks handover")
	}
	if err := handoverPoolIdentities(ctx, tx, agents, false); err != nil {
		return err
	}
	if installTriggers(ctx, tx) != nil || !checkHandoverTriggers(ctx, tx, true) {
		return errors.New("cannot install tasks handover triggers")
	}
	var integrity string
	if err := tx.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return errors.New("tasks handover failed integrity check")
	}
	var broken bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)").Scan(&broken); err != nil || broken {
		return errors.New("tasks handover failed foreign key check")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO handover_ready(singleton) VALUES(1)"); err != nil {
		return errors.New("cannot mark tasks handover ready")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("cannot commit tasks handover readiness")
	}
	return nil
}
