package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const handoverTable = "scheduler_handover"

// ImportLegacy runs before serving requests. Confirm only a committed import,
// including when the previous process died before its acknowledgement arrived.
func (s *Store) ImportLegacy(ctx context.Context, core modkit.Core) error {
	h, err := modkit.NewStrictHandover(core)
	if err != nil {
		return err
	}
	var marked bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM handover WHERE name=?)", handoverTable).Scan(&marked); err != nil {
		return err
	}
	if !marked {
		for range 3 {
			err = s.importPass(ctx, h)
			if !modkit.IsHandoverRestarted(err) {
				break
			}
		}
		if err != nil {
			return err
		}
	}
	return h.HandoverDone(ctx, handoverTable)
}

// Stage each page on the single connection. No transaction spans an RPC.
// Only the final transaction touches persistent state.
func (s *Store) importPass(ctx context.Context, h *modkit.StrictHandover) error {
	if _, err := s.db.ExecContext(ctx, "CREATE TEMP TABLE incoming AS SELECT "+columns+" FROM schedules WHERE 0"); err != nil {
		return err
	}
	defer s.db.Exec("DROP TABLE IF EXISTS temp.incoming")
	var after int64
	for {
		page, err := h.Handover(ctx, handoverTable, after, modproto.HandoverDefaultLimit)
		if err != nil {
			return err
		}
		if page.Done {
			return errors.New("scheduler data already transferred; restore the matching scheduler database")
		}
		if err := s.stagePage(ctx, page.Rows); err != nil {
			return err
		}
		if !page.More {
			break
		}
		after = page.Next
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO schedules (`+columns+`) SELECT * FROM incoming WHERE kind <> 'rrule';
 INSERT INTO rules(agent,incarnation,spec) SELECT agent,incarnation,spec FROM incoming WHERE kind='rrule';
 INSERT INTO handover(name) VALUES (?)`, handoverTable)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) stagePage(ctx context.Context, rows []map[string]any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO incoming VALUES(?,?,?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		if err := insertIncoming(stmt, row); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func insertIncoming(stmt *sql.Stmt, row map[string]any) error {
	invalid := errors.New("invalid scheduler handover row")
	if len(row) != 10 {
		return invalid
	}
	for _, key := range []string{"agent", "incarnation", "id", "kind", "spec", "recipient", "message_template", "next_fire_at", "created_at"} {
		if _, ok := row[key].(string); !ok {
			return invalid
		}
	}
	enabled, ok := row["enabled"].(json.Number)
	if !ok || enabled != "0" && enabled != "1" {
		return invalid
	}
	if row["kind"] == "rrule" && (row["id"] != "" || row["spec"] == "") {
		return invalid
	}
	_, err := stmt.Exec(row["agent"], row["incarnation"], row["id"], row["kind"], row["spec"], row["recipient"], row["message_template"], row["next_fire_at"], enabled, row["created_at"])
	return err
}
