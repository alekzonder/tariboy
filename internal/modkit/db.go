package modkit

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/alekzonder/tariboy/internal/migrate"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// timeLayout is the stored time format of the daemon (store.TimeLayout): UTC
// with nine fractional digits, so text order is time order. A test pins it.
const timeLayout = modproto.TimeLayout

// FormatTime returns t in the stored time format, converted to UTC. It equals
// store.FormatTime; the module cannot import the store.
func FormatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

// ParseInputTime reads an RFC 3339 time with any offset and returns it in UTC.
func ParseInputTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// ParseStoredTime reads only stored UTC times with nine fractional digits.
func ParseStoredTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil || len(s) != len(timeLayout) {
		return time.Time{}, fmt.Errorf("time is not in the stored format: %q", s)
	}
	return t.UTC(), nil
}

// NormalizeTimeValue converts RFC 3339 times to the stored format. Empty values
// stay empty and invalid values are returned unchanged with false.
func NormalizeTimeValue(v string) (string, bool) {
	if v == "" {
		return "", true
	}
	t, err := ParseInputTime(v)
	if err != nil {
		return v, false
	}
	return FormatTime(t), true
}

// IsUniqueViolation reports whether err is a SQLite UNIQUE or PRIMARY KEY failure.
func IsUniqueViolation(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code()
	return code == sqlite3.SQLITE_CONSTRAINT_UNIQUE || code == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY
}

// OpenDB opens the module's SQLite database at path with the settings of the
// daemon store (WAL, 5 s busy timeout, foreign keys on, one connection, so one
// writer) and applies the *.sql migrations in dir of migrations.
func OpenDB(path string, migrations fs.FS, dir string) (*sql.DB, error) {
	dsn := "file:" + url.PathEscape(path) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // single writer; serialize access to the file
	if err := migrate.Run(db, migrations, dir, nil); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}
