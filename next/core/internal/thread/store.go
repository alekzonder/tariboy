// Package thread stores registration and process metadata only.
package thread

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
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
	UpdatedAt   time.Time          `json:"updated_at"`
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
	found, err := q.Prepared(true).Select("metadata").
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
	query := s.db.From("threads").Prepared(true).Select("metadata").Order(goqu.C("rowid").Desc())
	if cwd != "" {
		query = query.Where(goqu.Ex{"cwd": cwd})
	}
	if active {
		query = query.Where(goqu.C("run").Neq(""))
	}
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

func GetTx(ctx context.Context, tx *sql.Tx, id string) (Metadata, error) {
	return read(ctx, goqu.NewTx("sqlite3", tx).From("threads"), id)
}
func RemoveAgent(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := goqu.NewTx("sqlite3", tx).Delete("threads").Prepared(true).
		Where(goqu.Func("json_extract", goqu.Cast(goqu.C("metadata"), "TEXT"), "$.agent").Eq(name)).Executor().ExecContext(ctx)
	return err
}
