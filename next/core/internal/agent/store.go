// Package agent owns agent configuration.
package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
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

// SavedSession keeps a binding while the next run uses incompatible settings.
type SavedSession struct {
	ExecutionMode string `json:"execution_mode,omitempty"`
	ID            string `json:"id"`
	Harness       string `json:"harness"`
	Digest        string `json:"digest"`
	CWD           string `json:"cwd"`
}

type Agent struct {
	CurrentThreadID string        `json:"current_thread_id,omitempty"`
	SavedSession    *SavedSession `json:"saved_session,omitempty"`
	Config
	SessionID     string `json:"session_id,omitempty"`
	ResetRequired bool   `json:"reset_required,omitempty"`
	Digest        string `json:"digest"`
	Running       bool   `json:"running"`
}

// SessionConflict identifies the setting preventing persistent resume.
// A temporary switch to fresh, exec or tmux leaves the binding unused.
func (a Agent) SessionConflict() string {
	b := a.SavedSession
	if b == nil || a.SessionPolicy != "persistent" {
		return ""
	}
	switch {
	case b.ExecutionMode != "" && b.ExecutionMode != a.ExecutionMode:
		return "execution mode"
	case b.Harness != a.Harness:
		return "harness"
	case b.Digest != a.Digest:
		return "image digest"
	default:
		return "working directory"
	}
}

var valid = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")

func Valid(name string) bool { return valid.MatchString(name) }

type Store struct{ db *goqu.Database }

func New(db *sql.DB) *Store {
	return &Store{goqu.New("sqlite3", db)}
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
		if a.CurrentThreadID == "" {
			limit -= len(`,"current_thread_id":"thread_"`) + 36
		}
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

// CheckSize also covers a pending first binding before a live edit commits.
func CheckSize(a Agent) error {
	_, err := encode(a)
	return err
}

func Insert(ctx context.Context, tx *sql.Tx, a Agent) error {
	data, err := encode(a)
	if err != nil {
		return err
	}
	result, err := goqu.NewTx("sqlite3", tx).Insert("agents").Prepared(true).
		Rows(goqu.Record{"name": a.Name, "config": data, "instance": "agent_" + uuid.NewString()}).
		OnConflict(goqu.DoNothing()).Executor().ExecContext(ctx)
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
	result, err := goqu.NewTx("sqlite3", tx).Update("agents").Prepared(true).
		Set(goqu.Record{"config": data}).Where(goqu.Ex{"name": a.Name}, goqu.C("config").IsNotNull()).
		Executor().ExecContext(ctx)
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
	return s.db.From("agents").Prepared(true).Select(goqu.V(true)).
		Where(goqu.Ex{"name": name, "config": nil}).ScanValContext(ctx, &pending)
}

func (s *Store) Forget(ctx context.Context, name string) error {
	_, err := s.db.Delete("agents").Prepared(true).
		Where(goqu.Ex{"name": name, "config": nil}).Executor().ExecContext(ctx)
	return err
}

func Remove(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := goqu.NewTx("sqlite3", tx).Update("agents").Prepared(true).
		Set(goqu.Record{"config": nil}).Where(goqu.Ex{"name": name}).Executor().ExecContext(ctx)
	return err
}

func Get(ctx context.Context, r storage.Reader, name string) (Agent, error) {
	var a Agent
	var data []byte
	query := goqu.From("agents").Select("config").Where(goqu.Ex{"name": name}, goqu.C("config").IsNotNull())
	if err := storage.Scan(ctx, r, query, &data); err != nil {
		return a, err
	}
	err := json.Unmarshal(data, &a)
	a.SetDefaults()
	return a, err
}

func (s *Store) Get(ctx context.Context, name string) (Agent, error) { return Get(ctx, s.db, name) }

func (s *Store) list() *goqu.SelectDataset {
	return s.db.From("agents").Prepared(true).
		Select("config").Where(goqu.C("config").IsNotNull()).Order(goqu.C("name").Asc())
}

func (s *Store) List(ctx context.Context) ([]Agent, error) {
	rows, err := s.list().Executor().QueryContext(ctx)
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
	page, err := storage.JSONPage[Agent](s.list().Where(goqu.C("name").Gt(after)).Executor().QueryContext(ctx))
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

func WithGrants(name string) *goqu.SelectDataset {
	return goqu.From("agents").
		LeftJoin(goqu.T("active_grants"), goqu.On(goqu.I("agents.name").Eq(goqu.I("active_grants.name")))).
		Where(goqu.Ex{"agents.name": name}, goqu.I("agents.config").IsNotNull())
}

// LiveGrants checks the running iteration's remaining grants in the caller's
// transaction. A new role must never give an old process more authority.
func LiveGrants(ctx context.Context, r storage.Reader, name string) ([]string, error) {
	var config, data []byte
	err := storage.Scan(ctx, r, WithGrants(name).Select("agents.config", "active_grants.grants"), &config, &data)
	if err != nil {
		return nil, err
	}
	if data == nil {
		var a Agent
		err = json.Unmarshal(config, &a)
		return a.Capabilities, err
	}
	var caps []string
	err = json.Unmarshal(data, &caps)
	return caps, err
}

func LimitGrants(ctx context.Context, tx *sql.Tx, a Agent) error {
	caps, err := LiveGrants(ctx, tx, a.Name)
	if err != nil {
		return err
	}
	caps = slices.DeleteFunc(caps, func(c string) bool { return !slices.Contains(a.Capabilities, c) })
	data, err := json.Marshal(caps)
	if err != nil {
		return err
	}
	_, err = goqu.NewTx("sqlite3", tx).Insert("active_grants").Prepared(true).
		Rows(goqu.Record{"name": a.Name, "grants": data}).
		OnConflict(goqu.DoUpdate("name", goqu.Record{"grants": goqu.I("excluded.grants")})).
		Executor().ExecContext(ctx)
	return err
}

func EndGrants(ctx context.Context, tx *sql.Tx, name string) error {
	_, err := goqu.NewTx("sqlite3", tx).Delete("active_grants").Prepared(true).
		Where(goqu.Ex{"name": name}).Executor().ExecContext(ctx)
	return err
}
