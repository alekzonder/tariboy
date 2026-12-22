// Package agent owns agent configuration.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

type Config struct {
	Name            string   `json:"name"`
	Image           string   `json:"image"`
	Harness         string   `json:"harness"`
	CWD             string   `json:"cwd,omitempty"`
	Model           string   `json:"model,omitempty"`
	Effort          string   `json:"effort,omitempty"`
	Prompt          string   `json:"prompt,omitempty"`
	ExecutionMode   string   `json:"execution_mode,omitempty"`
	SessionPolicy   string   `json:"session_policy,omitempty"`
	PermissionMode  string   `json:"permission_mode,omitempty"`
	Interactive     bool     `json:"interactive,omitempty"`
	IntervalSeconds int      `json:"interval_seconds,omitempty"`
	TimeoutSeconds  int      `json:"timeout_seconds,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
}

func (c *Config) SetDefaults() {
	if c.ExecutionMode == "" {
		c.ExecutionMode = "exec"
		if c.Interactive {
			c.ExecutionMode = "tmux"
		}
	}
	if c.SessionPolicy == "" {
		c.SessionPolicy = "fresh"
	}
}

type Agent struct {
	Config
	SessionID     string `json:"session_id,omitempty"`
	ResetRequired bool   `json:"reset_required,omitempty"`
	Digest        string `json:"digest"`
	Running       bool   `json:"running"`
}

var valid = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")

func Valid(name string) bool { return valid.MatchString(name) }

type Store struct{ db *sql.DB }

func Open(db *sql.DB) (*Store, error) {
	_, err := db.Exec(`
 CREATE TABLE IF NOT EXISTS agents(name TEXT PRIMARY KEY, config BLOB);`)
	return &Store{db: db}, err
}

// Keep the full public settings unless a legacy row needs its original
// encoding to fit a page.
func (a Agent) MarshalJSON() ([]byte, error) {
	type wire Agent
	data, err := json.Marshal(wire(a))
	if err != nil || len(data) <= storage.PageBytes-2 {
		return data, err
	}
	a.compact()
	return json.Marshal(wire(a))
}

func (a *Agent) compact() {
	defaults := Config{Interactive: a.Interactive}
	defaults.SetDefaults()
	if a.ExecutionMode == defaults.ExecutionMode {
		a.ExecutionMode = ""
	}
	if a.SessionPolicy == defaults.SessionPolicy {
		a.SessionPolicy = ""
	}
}

func encode(a Agent) ([]byte, error) {
	a.compact()
	data, err := a.MarshalJSON()
	// Reserve both array brackets and the extra byte when running changes to false.
	limit := storage.PageBytes - 2
	if a.Running {
		limit--
	}
	// Reserve the escaped native ID and reset flag even after settings updates.
	if a.SessionPolicy == "persistent" {
		id, _ := json.Marshal(a.SessionID)
		limit -= 6*1024 + 64
		if a.SessionID != "" {
			limit += len(id) + len(`,"session_id":`)
		}
		if a.ResetRequired {
			limit += len(`,"reset_required":true`)
		}
	}
	if len(data) > limit {
		return nil, errors.New("agent configuration too large")
	}
	return data, err
}

func Insert(ctx context.Context, tx *sql.Tx, a Agent) error {
	data, err := encode(a)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO agents(name,config) VALUES(?,?) ON CONFLICT DO NOTHING", a.Name, data)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil {
		return err
	} else if count == 0 {
		return errors.New("agent name already used")
	}
	return nil
}

func Save(ctx context.Context, tx *sql.Tx, a Agent) error {
	data, err := encode(a)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "UPDATE agents SET config=? WHERE name=? AND config IS NOT NULL", data, a.Name)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// A NULL config reserves the name until filesystem and host cleanup finish.
func (s *Store) Removing(ctx context.Context, name string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agents WHERE name=? AND config IS NULL)", name).Scan(&pending)
	return pending, err
}

func (s *Store) Forget(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM agents WHERE name=? AND config IS NULL", name)
	return err
}

func Remove(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := tx.ExecContext(ctx, "UPDATE agents SET config=NULL WHERE name=?", name)
	return err
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func Get(ctx context.Context, r reader, name string) (Agent, error) {
	var a Agent
	var data []byte
	if err := r.QueryRowContext(ctx, "SELECT config FROM agents WHERE name=? AND config IS NOT NULL", name).Scan(&data); err != nil {
		return a, err
	}
	err := json.Unmarshal(data, &a)
	a.SetDefaults()
	return a, err
}

func (s *Store) Get(ctx context.Context, name string) (Agent, error) { return Get(ctx, s.db, name) }
func (s *Store) List(ctx context.Context) ([]Agent, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT config FROM agents WHERE config IS NOT NULL ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Agent{}
	for rows.Next() {
		var a Agent
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &a); err != nil {
			return nil, err
		}
		a.SetDefaults()
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *Store) ListPage(ctx context.Context, after string) ([]Agent, error) {
	page, err := storage.JSONPage[Agent](s.db.QueryContext(ctx, "SELECT config FROM agents WHERE name>? AND config IS NOT NULL ORDER BY name", after))
	// Defaults omitted on disk may expand when returned to the caller.
	used := 1
	for i := range page {
		page[i].SetDefaults()
		data, e := page[i].MarshalJSON()
		if e != nil {
			return nil, e
		}
		used += len(data) + 1
		if used > storage.PageBytes {
			return page[:i], nil
		}
	}
	return page, err
}
