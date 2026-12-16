package modkit

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestOpenDBPragmasAndMigrations(t *testing.T) {
	t.Parallel()
	migrations := fstest.MapFS{
		"migrations/001_init.sql": {Data: []byte(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL);`)},
	}
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := OpenDB(path, migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode = %q, %v", mode, err)
	}
	var fk, busy int
	if err := db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys = %d, %v", fk, err)
	}
	if err := db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil || busy != 5000 {
		t.Fatalf("busy_timeout = %d, %v", busy, err)
	}
	if got := db.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("MaxOpenConnections = %d, want 1", got)
	}
	if _, err := db.Exec(`INSERT INTO t(v) VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	// A second open applies nothing again and keeps the data.
	db, err = OpenDB(path, migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d, %v", n, err)
	}
	if _, err := OpenDB(path, migrations, "missing"); err == nil {
		t.Fatal("OpenDB with a missing migrations directory succeeded")
	}
}

func TestIsUniqueViolation(t *testing.T) {
	t.Parallel()
	if IsUniqueViolation(nil) || IsUniqueViolation(errors.New("UNIQUE constraint failed")) {
		t.Fatal("classified a non-SQLite error as a uniqueness violation")
	}
	migrations := fstest.MapFS{
		"migrations/001_init.sql": {Data: []byte(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL UNIQUE CHECK(v <> ''));`)},
	}
	db, err := OpenDB(filepath.Join(t.TempDir(), "m.db"), migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO t VALUES (1, 'x')`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		constraint string
		id         int
		value      any
		unique     bool
	}{
		{"UNIQUE", 2, "x", true},
		{"PRIMARY KEY", 1, "y", true},
		{"CHECK", 2, "", false},
		{"NOT NULL", 2, nil, false},
	} {
		_, err := db.Exec(`INSERT INTO t VALUES (?, ?)`, tc.id, tc.value)
		if err == nil || IsUniqueViolation(fmt.Errorf("insert: %w", err)) != tc.unique {
			t.Errorf("%s: expected uniqueness violation = %t for %v", tc.constraint, tc.unique, err)
		}
	}
}
