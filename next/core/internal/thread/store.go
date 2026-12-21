// Package thread stores registration and process metadata only.
package thread

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type Config struct {
	Title          string         `json:"title,omitempty"`
	Harness        string         `json:"harness"`
	CWD            string         `json:"cwd"`
	Model          string         `json:"model,omitempty"`
	Effort         string         `json:"effort,omitempty"`
	PermissionMode string         `json:"permission_mode,omitempty"`
	HarnessOptions map[string]any `json:"harness_options,omitempty"`
}

type Metadata struct {
	Config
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

type Store struct{ db *sql.DB }

func Open(db *sql.DB) (*Store, error) {
	_, err := db.Exec("CREATE TABLE IF NOT EXISTS threads(id TEXT PRIMARY KEY, cwd TEXT NOT NULL, run TEXT NOT NULL, metadata BLOB NOT NULL)")
	return &Store{db}, err
}
func (s *Store) Get(ctx context.Context, id string) (Metadata, error) {
	var b []byte
	var m Metadata
	if err := s.db.QueryRowContext(ctx, "SELECT metadata FROM threads WHERE id=?", id).Scan(&b); err != nil {
		return m, err
	}
	err := json.Unmarshal(b, &m)
	return m, err
}
func (s *Store) List(ctx context.Context, cwd string, active bool) ([]Metadata, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT metadata FROM threads WHERE (?1='' OR cwd=?1) AND (NOT ?2 OR run!='') ORDER BY rowid DESC", cwd, active)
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
	if m.Status == "removed" {
		_, err := tx.ExecContext(ctx, "DELETE FROM threads WHERE id=?", m.ID)
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO threads VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET cwd=excluded.cwd,run=excluded.run,metadata=excluded.metadata`, m.ID, m.CWD, m.RunID, data)
	return err
}
