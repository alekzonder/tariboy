// Package taskstest opens isolated Tasks databases for tests and benchmarks.
package taskstest

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/tasks/migrations"
)

// Store supplies the private writer and a separate read-only pool.
type Store struct {
	DB     *sql.DB
	reader *sql.DB
}

func (s *Store) Reader() *sql.DB { return s.reader }
func (s *Store) Close() error    { return errors.Join(s.reader.Close(), s.DB.Close()) }

func Open(t testing.TB) *Store {
	t.Helper()
	return OpenAt(t, filepath.Join(t.TempDir(), "tasks.db"))
}

// OpenAt opens or reopens the test file at path and closes it on cleanup.
func OpenAt(t testing.TB, path string) *Store {
	t.Helper()
	db, err := modkit.OpenDB(path, migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro&_pragma=query_only(1)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)")
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	reader.SetMaxOpenConns(4)
	s := &Store{DB: db, reader: reader}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := reader.Ping(); err != nil {
		t.Fatal(err)
	}
	return s
}
