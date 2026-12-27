// Package thread stores registration and process metadata only.
package thread

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
	"modernc.org/sqlite"
)

type Config struct {
	ExecutionMode  string         `json:"execution_mode,omitempty"`
	Title          string         `json:"title,omitempty"`
	Harness        string         `json:"harness"`
	CWD            string         `json:"cwd"`
	Model          string         `json:"model,omitempty"`
	Effort         string         `json:"effort,omitempty"`
	PermissionMode string         `json:"permission_mode,omitempty"`
	HarnessOptions map[string]any `json:"harness_options,omitempty"`
}

type Metadata struct {
	Agent          string `json:"agent,omitempty"`
	AgentInstance  string `json:"agent_instance,omitempty"`
	IterationID    string `json:"iteration_id,omitempty"`
	ParentThreadID string `json:"parent_thread_id,omitempty"`
	Digest         string `json:"digest,omitempty"`
	Config
	LastRunID   string             `json:"last_run_id,omitempty"`
	ExitCode    *int               `json:"exit_code,omitempty"`
	NativeTitle string             `json:"native_title,omitempty"`
	ID          string             `json:"id"`
	SessionID   string             `json:"session_id,omitempty"`
	RunID       string             `json:"run_id,omitempty"`
	Status      string             `json:"status"`
	Proxied     bool               `json:"proxied,omitempty"`
	Reason      string             `json:"reason,omitempty"`
	Resume      harnesskit.Support `json:"resume"`
	History     harnesskit.Support `json:"history"`
	CreatedAt   time.Time          `json:"created_at"`
	ArchivedAt  string             `json:"archived_at,omitempty"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// Keep the archive column independent of session metadata writes.
var metadata = goqu.L("CASE WHEN archived_at IS NULL THEN metadata ELSE json_set(CAST(metadata AS TEXT), '$.archived_at', archived_at) END")

// SQLite's built-in lower only handles ASCII.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction("tariboy_lower", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		text, _ := args[0].(string)
		return strings.ToLower(text), nil
	})
}

func withScope(q *goqu.SelectDataset, scope string) (*goqu.SelectDataset, error) {
	switch scope {
	case "", "active":
		q = q.Where(goqu.C("archived_at").IsNull())
	case "archived":
		q = q.Where(goqu.C("archived_at").IsNotNull())
	case "all":
	default:
		return nil, harnesskit.ErrInvalid
	}
	return q, nil
}

func byTitle(q *goqu.SelectDataset, query string) *goqu.SelectDataset {
	if text := strings.ToLower(strings.TrimSpace(query)); text != "" {
		q = q.Where(goqu.Or(
			goqu.L("instr(tariboy_lower(json_extract(CAST(metadata AS TEXT), '$.title')),?)>0", text),
			goqu.L("instr(tariboy_lower(json_extract(CAST(metadata AS TEXT), '$.native_title')),?)>0", text),
		))
	}
	return q
}

type Store struct{ db *goqu.Database }

func New(db *sql.DB) *Store {
	return &Store{goqu.New("sqlite3", db)}
}

func (s *Store) Get(ctx context.Context, id string) (Metadata, error) {
	return read(ctx, s.db.From("threads"), id)
}
func read(ctx context.Context, q *goqu.SelectDataset, id string) (Metadata, error) {
	var b []byte
	var m Metadata
	found, err := q.Prepared(true).Select(metadata).
		Where(goqu.Ex{"id": id}).ScanValContext(ctx, &b)
	if err != nil {
		return m, err
	}
	if !found {
		return m, sql.ErrNoRows
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

func (s *Store) List(ctx context.Context, cwd string, active bool) ([]Metadata, error) {
	return s.Query(ctx, Query{CWD: cwd, Active: active})
}

type Query struct {
	CWD, Agent, Before, Scope, Query string
	Active, Standalone, Page         bool
}

func standaloneSessions(q *goqu.SelectDataset) *goqu.SelectDataset {
	meta := goqu.Cast(goqu.C("metadata"), "TEXT")
	owner := goqu.Func("json_extract", meta, "$.agent")
	mode := goqu.Func("json_extract", meta, "$.execution_mode")
	return q.Where(owner.IsNull(), goqu.Func("coalesce", mode, "session").Eq("session"))
}

func (s *Store) Query(ctx context.Context, q Query) ([]Metadata, error) {
	query := s.db.From("threads").Prepared(true).Select(metadata)
	if q.CWD != "" {
		query = query.Where(goqu.Ex{"cwd": q.CWD})
	}
	if q.Active {
		query = query.Where(goqu.C("run").Neq(""))
	} else {
		var err error
		query, err = withScope(query, q.Scope)
		if err != nil {
			return nil, err
		}
		query = byTitle(query, q.Query)
	}

	if q.Standalone {
		query = standaloneSessions(query)
	} else if q.Agent != "" {
		query = query.Where(goqu.Func("json_extract", goqu.Cast(goqu.C("metadata"), "TEXT"), "$.agent").Eq(q.Agent))
	}
	if q.Scope == "archived" {
		stamp := goqu.C("archived_at")
		if q.Before != "" {
			before := query.Select(stamp).Where(goqu.Ex{"id": q.Before})
			query = query.Where(goqu.Or(stamp.Lt(before), goqu.And(stamp.Eq(before), goqu.C("id").Gt(q.Before))))
		}
		query = query.Order(stamp.Desc(), goqu.C("id").Asc())
	} else {
		query = query.Order(goqu.C("rowid").Desc())
		if q.Before != "" {
			before := query.Select("rowid").Where(goqu.Ex{"id": q.Before})
			query = query.Where(goqu.C("rowid").Lt(before))
		}
	}
	if q.Page {
		return storage.JSONPage[Metadata](query.Executor().QueryContext(ctx))
	}
	return readMetadata(ctx, query)
}

func readMetadata(ctx context.Context, query *goqu.SelectDataset) ([]Metadata, error) {
	rows, err := query.Executor().QueryContext(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Metadata{}
	for rows.Next() {
		var b []byte
		var m Metadata
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

func Save(ctx context.Context, tx *sql.Tx, m Metadata) error {
	q := goqu.NewTx("sqlite3", tx)
	if m.Status == "removed" {
		_, err := q.Delete("threads").Prepared(true).Where(goqu.Ex{"id": m.ID}).Executor().ExecContext(ctx)
		return err
	}
	m.ArchivedAt = ""
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = q.Insert("threads").Prepared(true).
		Rows(goqu.Record{"id": m.ID, "cwd": m.CWD, "run": m.RunID, "metadata": data}).
		OnConflict(goqu.DoUpdate("id", goqu.Record{
			"cwd": goqu.I("excluded.cwd"), "run": goqu.I("excluded.run"), "metadata": goqu.I("excluded.metadata"),
		})).Executor().ExecContext(ctx)
	return err
}

// Fixed precision keeps byte order chronological even for whole seconds.
const archiveFormat = "2006-01-02T15:04:05.000000000Z"

func SetArchived(ctx context.Context, tx *sql.Tx, id string, archived bool) error {
	var stamp *string
	if archived {
		now := time.Now().UTC().Format(archiveFormat)
		stamp = &now
	}
	_, err := goqu.NewTx("sqlite3", tx).Update("threads").Prepared(true).Set(goqu.Record{"archived_at": stamp}).Where(goqu.Ex{"id": id}).Executor().ExecContext(ctx)
	return err
}

func GetTx(ctx context.Context, tx *sql.Tx, id string) (Metadata, error) {
	return read(ctx, goqu.NewTx("sqlite3", tx).From("threads"), id)
}
func RemoveAgent(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := goqu.NewTx("sqlite3", tx).Delete("threads").Prepared(true).
		Where(goqu.Func("json_extract", goqu.Cast(goqu.C("metadata"), "TEXT"), "$.agent").Eq(name)).Executor().ExecContext(ctx)
	return err
}
