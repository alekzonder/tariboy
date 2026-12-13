package tasksmodule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

const handoverAttempts = 3
const handoverStagePrefix = "handover_stage_"

// Use the dependency order of migration 0001. Only these identifiers can
// enter a statement. Column names from a page are never interpolated.
var handoverTables = []string{
	"task_queues", "task_workflow_images", "task_workflow_versions",
	"task_legacy_keys_migrated", "task_workflow_ingress_state", "task_reminders",
	"task_agent_goals", "task_event_cursor", "task_idempotency", "task_mail_close_outbox",
	"task_queue_owners", "task_agent_pools", "task_agent_pool_members",
	"task_queue_workflow_triggers", "task_queue_workflows", "task_queue_secrets",
	"task_queue_source_runs", "task_queue_source_items", "tasks", "task_key_aliases",
	"task_relations", "task_comments", "task_waiting_for", "task_events",
	"task_notification_outbox", "task_workflow_holders", "task_status_visits",
	"task_transition_requests", "task_script_runs", "task_artifacts",
}

var handoverCounters = map[string]string{
	"task_workflow_versions":       "id",
	"task_mail_close_outbox":       "id",
	"task_agent_pools":             "id",
	"task_queue_workflow_triggers": "id",
	"task_queue_source_runs":       "id",
	"tasks":                        "id",
	"task_relations":               "id",
	"task_comments":                "id",
	"task_waiting_for":             "id",
	"task_events":                  "sequence",
	"task_status_visits":           "id",
	"task_transition_requests":     "id",
	"task_script_runs":             "id",
	"task_artifacts":               "id",
}

// The startup coordinator supplies a *modkit.StrictHandover. A table load
// has no authority to acknowledge ownership.
type handoverSource interface {
	Handover(context.Context, string, int64, int) (modproto.HandoverResponse, error)
}

type handoverTable struct {
	name, stage string
	columns     []handoverColumn
	rowID       int // index of a single INTEGER PRIMARY KEY, or -1 for implicit rowids
}

type handoverColumn struct {
	name, kind string
	required   bool
}

// loadHandoverTable runs before the service starts, with the workdir locked.
// Never carry a transaction or connection across a call to the core.
func (db *database) loadHandoverTable(ctx context.Context, source handoverSource, table string, limit int) error {
	if !slices.Contains(handoverTables, table) || limit < 1 || limit > modproto.HandoverMaxLimit {
		return errors.New("invalid tasks handover request")
	}
	target := handoverTable{name: table, stage: handoverStagePrefix + table, rowID: -1}
	if err := target.readColumns(ctx, db.reader); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("cannot inspect handover table %s", table)
	}
	for range handoverAttempts {
		err := target.loadPass(ctx, db.writer, source, limit)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return nil
		}
		if !modkit.IsHandoverRestarted(err) {
			return fmt.Errorf("import %s: %w", table, err)
		}
	}
	return fmt.Errorf("handover restarted too many times for %s", table)
}

func (t *handoverTable) readColumns(ctx context.Context, reader *sql.DB) error {
	rows, err := reader.QueryContext(ctx, `SELECT name,type,"notnull" OR pk>0,pk FROM pragma_table_info(?) ORDER BY cid`, t.name)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := 0
	for rows.Next() {
		var c handoverColumn
		var pk int
		if err := rows.Scan(&c.name, &c.kind, &c.required, &pk); err != nil {
			return err
		}
		if pk > 0 {
			keys++
			if c.kind == "INTEGER" {
				t.rowID = len(t.columns)
			}
		}
		t.columns = append(t.columns, c)
	}
	if keys != 1 {
		t.rowID = -1
	}
	if len(t.columns) == 0 {
		return errors.New("missing handover columns")
	}
	return rows.Err()
}

func (t *handoverTable) loadPass(ctx context.Context, writer *sql.DB, source handoverSource, limit int) error {
	if err := t.resetStage(ctx, writer); err != nil {
		return errors.New("cannot prepare empty destination")
	}
	var after, sequence int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := source.Handover(ctx, t.name, after, limit)
		if modkit.IsHandoverRestarted(err) {
			return err
		}
		if err != nil {
			return errors.New("cannot read handover page")
		}
		if !t.validPage(page, after, limit) {
			return errors.New("invalid handover page")
		}
		if page.Sequence != nil {
			sequence = *page.Sequence
		}
		if err := t.stagePage(ctx, writer, page, after); err != nil {
			return errors.New("cannot stage handover page")
		}
		if !page.More {
			return t.finish(ctx, writer, sequence)
		}
		after = page.Next
	}
}

func (t *handoverTable) validPage(page modproto.HandoverResponse, after int64, limit int) bool {
	if page.Done || page.Rows == nil || len(page.Rows) > limit {
		return false
	}
	if len(page.Rows) == 0 {
		if after != 0 || page.More || page.Next != 0 {
			return false
		}
	} else if page.Next <= after {
		return false
	}
	if after != 0 {
		return page.Sequence == nil
	}
	key := handoverCounters[t.name]
	if key == "" {
		return page.Sequence == nil || *page.Sequence == 0
	}

	// On AUTOINCREMENT tables the cursor is an allocated key. Check it
	// here too, since restart probes never stage rows or restore counters.
	if page.Sequence == nil || *page.Sequence < page.Next {
		return false
	}
	if len(page.Rows) == 0 {
		return true
	}
	n, ok := page.Rows[len(page.Rows)-1][key].(json.Number)
	id, err := n.Int64()
	return ok && err == nil && id == page.Next
}

func (t *handoverTable) resetStage(ctx context.Context, writer *sql.DB) error {
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := t.requireEmpty(ctx, tx); err != nil {
		return err
	}
	// Keep staging on the same disk as the database, without constraints.
	// In particular a parent can arrive on a later page than its child.
	if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+t.stage); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE "+t.stage+" AS SELECT * FROM "+t.name+" WHERE 0"); err != nil {
		return err
	}
	return tx.Commit()
}

func (t *handoverTable) requireEmpty(ctx context.Context, tx *sql.Tx) error {
	var used bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM `+t.name+`)
		OR EXISTS(SELECT 1 FROM handover_tables WHERE table_name=?)
		OR EXISTS(SELECT 1 FROM sqlite_sequence WHERE name=?)`, t.name, t.name).Scan(&used)
	if err != nil || used {
		return errors.New("destination not empty or unavailable")
	}
	return nil
}

func (t *handoverTable) stagePage(ctx context.Context, writer *sql.DB, page modproto.HandoverResponse, after int64) error {
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+t.stage+" VALUES (?"+strings.Repeat(",?", len(t.columns)-1)+")")
	if err != nil {
		return err
	}
	defer stmt.Close()
	values := make([]any, len(t.columns))
	for _, row := range page.Rows {
		if !t.decodeRow(row, values) {
			return errors.New("invalid row")
		}
		if t.rowID >= 0 {
			key := values[t.rowID].(int64)
			if key <= after {
				return errors.New("out-of-order key")
			}
			after = key
		}
		if _, err := stmt.ExecContext(ctx, values...); err != nil {
			return err
		}
	}
	if t.rowID >= 0 && page.Next != after {
		return errors.New("inconsistent cursor")
	}
	return tx.Commit()
}

func (t *handoverTable) decodeRow(row map[string]any, values []any) bool {
	if len(row) != len(t.columns) {
		return false
	}
	for i, c := range t.columns {
		value, ok := row[c.name]
		if !ok {
			return false
		}
		values[i], ok = c.decode(value)
		if !ok {
			return false
		}
	}
	return true
}

func (c handoverColumn) decode(value any) (any, bool) {
	if value == nil {
		return nil, !c.required
	}
	switch c.kind {
	case "TEXT":
		s, ok := value.(string)
		return s, ok && utf8.ValidString(s)
	case "INTEGER":
		n, ok := value.(json.Number)
		i, err := n.Int64()
		return i, ok && err == nil
	case "REAL":
		n, ok := value.(json.Number)
		f, err := n.Float64()
		if !ok || err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, false
		}
		if f == 0 {
			// ParseFloat can silently round a nonzero number to zero.
			mantissa := n.String()
			if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
				mantissa = mantissa[:i]
			}
			return f, !strings.ContainsAny(mantissa, "123456789")
		}
		return f, true
	}
	return nil, false
}

func (t *handoverTable) finish(ctx context.Context, writer *sql.DB, sequence int64) error {
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("cannot begin handover transaction")
	}
	defer tx.Rollback()
	if err := t.requireEmpty(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys=ON"); err != nil {
		return errors.New("cannot defer foreign keys")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO "+t.name+" SELECT * FROM "+t.stage); err != nil {
		return errors.New("cannot insert staged rows")
	}
	if key := handoverCounters[t.name]; key != "" {
		if err := t.restoreSequence(ctx, tx, key, sequence); err != nil {
			return errors.New("cannot restore allocation counter")
		}
	}
	if _, err := tx.ExecContext(ctx, "DROP TABLE "+t.stage); err != nil {
		return errors.New("cannot drop staging table")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO handover_tables(table_name) VALUES(?)", t.name); err != nil {
		return errors.New("cannot record imported table")
	}
	if err := tx.Commit(); err != nil {
		return errors.New("cannot commit imported table")
	}
	return nil
}

func (t *handoverTable) restoreSequence(ctx context.Context, tx *sql.Tx, key string, sequence int64) error {
	var high int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX("+key+"),0) FROM "+t.name).Scan(&high); err != nil || high > sequence {
		return errors.New("invalid allocation counter")
	}
	// sqlite_sequence.name has no UNIQUE constraint. Replace the row SQLite
	// created on INSERT, even when the last allocation was since deleted.
	if _, err := tx.ExecContext(ctx, "DELETE FROM sqlite_sequence WHERE name=?", t.name); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO sqlite_sequence(name,seq) VALUES(?,?)", t.name, sequence)
	return err
}
