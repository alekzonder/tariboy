// Package storetest gives tests a migrated daemon database without running
// every migration again for each test. The first call in a test binary opens a
// database with store.Open, so the real migration code builds the template;
// later calls copy the template file.
package storetest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var (
	templateOnce  sync.Once
	templateBytes []byte
	templateErr   error
)

func template() ([]byte, error) {
	templateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "storetest-")
		if err != nil {
			templateErr = err
			return
		}
		defer os.RemoveAll(dir)
		s, err := store.Open(filepath.Join(dir, "template.db"))
		if err != nil {
			templateErr = fmt.Errorf("build template database: %w", err)
			return
		}
		out := filepath.Join(dir, "out.db")
		err = s.BackupTo(out)
		if closeErr := s.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			templateErr = fmt.Errorf("copy template database: %w", err)
			return
		}
		templateBytes, templateErr = os.ReadFile(out)
	})
	return templateBytes, templateErr
}

// Seed writes a migrated database to path, which must not exist yet. Use it
// when the code under test opens the database itself, such as a daemon.
func Seed(t testing.TB, path string) {
	t.Helper()
	b, err := template()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatalf("seed database: %v", err)
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// DBAgentSource is an agent projection source over a test database: it
// reads the agents and groups tables through the given pool, so a task
// service under test can load its AgentSnapshot from the rows the test
// seeded. Pass the store's read pool to mirror the production route.
type DBAgentSource struct{ DB *sql.DB }

// AgentSource returns the DBAgentSource over db.
func AgentSource(db *sql.DB) DBAgentSource { return DBAgentSource{DB: db} }

func (s DBAgentSource) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT name, enabled, "group", image_ref, goal_enabled, current_goal_task_key,
			error_reason, status_message FROM agents ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modproto.AgentView
	for rows.Next() {
		var v modproto.AgentView
		var enabled, goalEnabled int
		var errorReason, statusMessage string
		if err := rows.Scan(&v.Name, &enabled, &v.Group, &v.Image, &goalEnabled, &v.CurrentGoalTaskKey,
			&errorReason, &statusMessage); err != nil {
			return nil, err
		}
		v.Enabled = enabled != 0
		v.GoalEnabled = goalEnabled != 0
		// Mirror agent.ModuleView: a policy halt, or any halt (idle included).
		v.PolicyHalted = errorReason != ""
		v.Halted = v.PolicyHalted || strings.HasPrefix(statusMessage, "idle_limit")
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s DBAgentSource) Groups(ctx context.Context) ([]modproto.GroupView, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name FROM groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modproto.GroupView
	for rows.Next() {
		var v modproto.GroupView
		if err := rows.Scan(&v.Name); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Open returns a migrated database in a new temporary directory. It is closed
// when the test ends.
func Open(t testing.TB) *store.Store {
	t.Helper()
	return OpenAt(t, filepath.Join(t.TempDir(), "tariboyd.db"))
}

// OpenAt seeds path and opens it. It is closed when the test ends.
func OpenAt(t testing.TB, path string) *store.Store {
	t.Helper()
	Seed(t, path)
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// A test database is thrown away, so commits need not wait for fsync.
	if _, err := s.DB.Exec(`PRAGMA synchronous = OFF`); err != nil {
		t.Fatal(err)
	}
	return s
}
