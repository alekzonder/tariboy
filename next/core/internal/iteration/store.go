// Package iteration owns the launch record and iteration history.
package iteration

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

type Iteration struct {
	ID            string    `json:"id"`
	Agent         string    `json:"agent"`
	ExecutionMode string    `json:"execution_mode,omitempty"`
	SessionPolicy string    `json:"session_policy,omitempty"`
	Harness       string    `json:"harness,omitempty"`
	CWD           string    `json:"cwd,omitempty"`
	SessionID     string    `json:"session_id,omitempty"`
	TurnID        string    `json:"turn_id,omitempty"`
	Delivery      string    `json:"delivery,omitempty"`
	Digest        string    `json:"digest"`
	Trigger       string    `json:"trigger"`
	Letters       []int64   `json:"letters,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	EndedAt       time.Time `json:"ended_at,omitzero"`
	Status        string    `json:"status"`
	Reason        string    `json:"reason,omitempty"`
	ErrorCode     string    `json:"error_code,omitempty"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	ExitCode      int       `json:"exit_code"`
}

type Store struct{ db *sql.DB }

func Open(db *sql.DB) (*Store, error) {
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS iterations(id TEXT PRIMARY KEY, agent TEXT NOT NULL, running BOOLEAN NOT NULL, data BLOB NOT NULL);
 CREATE UNIQUE INDEX IF NOT EXISTS one_iteration ON iterations(agent) WHERE running;
 CREATE INDEX IF NOT EXISTS history ON iterations(agent);`)
	return &Store{db}, err
}

func RemoveAgent(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM iterations WHERE agent=?", name)
	return err
}

func Insert(ctx context.Context, tx *sql.Tx, it Iteration) error {
	data, err := json.Marshal(it)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO iterations(id,agent,running,data) VALUES(?,?,TRUE,?)", it.ID, it.Agent, data)
	return err
}

// Only the first terminal transition can commit a completion event.
func Update(ctx context.Context, tx *sql.Tx, it *Iteration) error {
	data, err := json.Marshal(it)
	if err != nil {
		return err
	}
	return tx.QueryRowContext(ctx, "UPDATE iterations SET running=?,data=? WHERE id=? AND running RETURNING id", it.Status == "running", data, it.ID).Scan(&it.ID)
}

func scan(row interface{ Scan(...any) error }) (Iteration, error) {
	var it Iteration
	var data []byte
	if err := row.Scan(&data); err != nil {
		return it, err
	}
	err := json.Unmarshal(data, &it)
	return it, err
}

func (s *Store) Get(ctx context.Context, id string) (Iteration, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT data FROM iterations WHERE id=?", id))
}
func (s *Store) Latest(ctx context.Context, name string) (Iteration, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT data FROM iterations WHERE agent=? ORDER BY rowid DESC LIMIT 1", name))
}

func (s *Store) List(ctx context.Context, name string) ([]Iteration, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT data FROM iterations WHERE agent=? ORDER BY rowid DESC", name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Iteration{}
	for rows.Next() {
		it, err := scan(rows)
		if err != nil {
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
	if after == "" {
		return summaries(storage.JSONPage[Iteration](s.db.QueryContext(ctx, "SELECT data FROM iterations WHERE agent=? ORDER BY rowid DESC", name)))
	}
	return summaries(storage.JSONPage[Iteration](s.db.QueryContext(ctx, `SELECT data FROM iterations
 WHERE agent=? AND rowid < (SELECT rowid FROM iterations WHERE agent=? AND id=?)
 ORDER BY rowid DESC`, name, name, after)))
}
