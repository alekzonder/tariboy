package modkit

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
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

func TestTimeHelpersMatchStore(t *testing.T) {
	t.Parallel()
	const earlier = "2026-07-06T09:00:00.000000010Z"
	const later = "2026-07-06T09:00:00.000000011Z"
	for _, in := range []string{
		earlier, later, "2026-07-06T09:00:00.00000001Z",
		"2026-07-06T09:00:00Z", "2026-07-06T09:00:00+03:00", "2026-07-06T09:00:00.5-07:30",
		"2026-07-06T09:00:00.123456789Z", "2026-07-06T09:00:00.000000000Z",
		"2026-09-03T12:00:00.123Z", "2026-09-03T12:00:00.123456789+01:00", "2026-02-30T12:00:00.123456789Z",
		"2026-07-06", "2026-07-06 09:00:00Z", "2026-07-06T09:00:00", "yesterday", " 2026-07-06T09:00:00Z", "",
	} {
		got, err := ParseStoredTime(in)
		want, wantErr := store.ParseTime(in)
		if got != want || got.Location() != time.UTC || fmt.Sprint(err) != fmt.Sprint(wantErr) {
			t.Errorf("ParseStoredTime(%q) = %v, %v, want %v, %v", in, got, err, want, wantErr)
		}
		got, err = ParseInputTime(in)
		want, wantErr = store.ParseInputTime(in)
		if got != want || got.Location() != time.UTC || fmt.Sprint(err) != fmt.Sprint(wantErr) {
			t.Errorf("ParseInputTime(%q) = %v, %v, want %v, %v", in, got, err, want, wantErr)
		}
		value, ok := NormalizeTimeValue(in)
		expected, wantOK := store.NormalizeTimeValue(in)
		if value != expected || ok != wantOK {
			t.Errorf("NormalizeTimeValue(%q) = %q, %t, want %q, %t", in, value, ok, expected, wantOK)
		}
	}
	a, _ := ParseStoredTime(earlier)
	b, _ := ParseStoredTime(later)
	if b.Sub(a) != time.Nanosecond || FormatTime(a) >= FormatTime(b) {
		t.Errorf("lost nanosecond ordering of %v and %v", a, b)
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
