// Package iteration owns the launch record and iteration history.
package iteration

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/doug-martin/goqu/v9"
)

type Iteration struct {
	Model          string    `json:"model,omitempty"`
	Effort         string    `json:"effort,omitempty"`
	PermissionMode string    `json:"permission_mode,omitempty"`
	ThreadID       string    `json:"thread_id,omitempty"`
	Forked         bool      `json:"forked,omitempty"`
	ID             string    `json:"id"`
	Agent          string    `json:"agent"`
	ExecutionMode  string    `json:"execution_mode,omitempty"`
	SessionPolicy  string    `json:"session_policy,omitempty"`
	Harness        string    `json:"harness,omitempty"`
	CWD            string    `json:"cwd,omitempty"`
	SessionID      string    `json:"session_id,omitempty"`
	TurnID         string    `json:"turn_id,omitempty"`
	Delivery       string    `json:"delivery,omitempty"`
	Digest         string    `json:"digest"`
	Trigger        string    `json:"trigger"`
	Letters        []int64   `json:"letters,omitempty"`
	StartedAt      time.Time `json:"started_at"`
	EndedAt        time.Time `json:"ended_at,omitzero"`
	Status         string    `json:"status"`
	Reason         string    `json:"reason,omitempty"`
	ErrorCode      string    `json:"error_code,omitempty"`
	ErrorMessage   string    `json:"error_message,omitempty"`
	ExitCode       int       `json:"exit_code"`
}

type Store struct{ db *goqu.Database }

func New(db *sql.DB) *Store {
	return &Store{goqu.New("sqlite3", db)}
}

func RemoveAgent(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := goqu.NewTx("sqlite3", tx).Delete("iterations").Prepared(true).
		Where(goqu.Ex{"agent": name}).Executor().ExecContext(ctx)
	return err
}

func Insert(ctx context.Context, tx *sql.Tx, it Iteration) error {
	data, err := json.Marshal(it)
	if err != nil {
		return err
	}
	_, err = goqu.NewTx("sqlite3", tx).Insert("iterations").Prepared(true).
		Rows(goqu.Record{"id": it.ID, "agent": it.Agent, "running": true, "data": data}).
		Executor().ExecContext(ctx)
	return err
}

// Only the first terminal transition can commit a completion event.
func Update(ctx context.Context, tx *sql.Tx, it *Iteration) error {
	data, err := json.Marshal(it)
	if err != nil {
		return err
	}
	result, err := goqu.NewTx("sqlite3", tx).Update("iterations").Prepared(true).
		Set(goqu.Record{"running": it.Status == "running", "data": data}).
		Where(goqu.Ex{"id": it.ID, "running": true}).Executor().ExecContext(ctx)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func read(ctx context.Context, query *goqu.SelectDataset) (Iteration, error) {
	var it Iteration
	var data []byte
	found, err := query.ScanValContext(ctx, &data)
	if err != nil {
		return it, err
	}
	if !found {
		return it, sql.ErrNoRows
	}
	err = json.Unmarshal(data, &it)
	return it, err
}

func (s *Store) Get(ctx context.Context, id string) (Iteration, error) {
	return read(ctx, s.db.From("iterations").Prepared(true).Select("data").Where(goqu.Ex{"id": id}))
}

func (s *Store) history(name string) *goqu.SelectDataset {
	return s.db.From("iterations").Prepared(true).Select("data").
		Where(goqu.Ex{"agent": name}).Order(goqu.C("rowid").Desc())
}

func (s *Store) Latest(ctx context.Context, name string) (Iteration, error) {
	return read(ctx, s.history(name).Limit(1))
}

func (s *Store) List(ctx context.Context, name string) ([]Iteration, error) {
	rows, err := s.history(name).Executor().QueryContext(ctx)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Iteration{}
	for rows.Next() {
		var it Iteration
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &it); err != nil {
			return nil, err
		}
		list = append(list, it)
	}
	return summaries(list, rows.Err())
}

func summaries(list []Iteration, err error) ([]Iteration, error) {
	for i := range list {
		list[i].ErrorCode, list[i].ErrorMessage = "", ""
	}
	return list, err
}

func (s *Store) ListPage(ctx context.Context, name, after string) ([]Iteration, error) {
	query := s.history(name)
	if after != "" {
		cursor := s.db.From("iterations").Select("rowid").Where(goqu.Ex{"agent": name, "id": after})
		query = query.Where(goqu.C("rowid").Lt(cursor))
	}
	return summaries(storage.JSONPage[Iteration](query.Executor().QueryContext(ctx)))
}

// ThreadIDs returns iteration IDs in execution order for the thread's audit trail.
func (s *Store) ThreadIDs(ctx context.Context, name, id string) ([]string, error) {
	var ids []string
	err := s.db.From("iterations").Prepared(true).Select("id").
		Where(goqu.Ex{"agent": name}, goqu.Func("json_extract", goqu.Cast(goqu.C("data"), "TEXT"), "$.thread_id").Eq(id)).
		Order(goqu.C("rowid").Asc()).ScanValsContext(ctx, &ids)
	return ids, err
}
