package modkit

import (
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alekzonder/tariboy/internal/store"
)

func TestFormatTimeEqualsStoreFormatTime(t *testing.T) {
	t.Parallel()
	zone := time.FixedZone("x", 3*3600)
	for _, tm := range []time.Time{
		time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 8, 10, 0, 0, 10, time.UTC),
		time.Date(2026, 12, 8, 13, 0, 0, 123456789, zone),
		{},
	} {
		if got, want := FormatTime(tm), store.FormatTime(tm); got != want {
			t.Errorf("FormatTime(%v) = %q, store = %q", tm, got, want)
		}
	}
	if timeLayout != store.TimeLayout {
		t.Errorf("timeLayout = %q, store.TimeLayout = %q", timeLayout, store.TimeLayout)
	}
}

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
