package modkit

import (
	"database/sql"
	"io/fs"
	"net/url"
	"time"

	_ "modernc.org/sqlite" // the SQLite driver the daemon store uses

	"github.com/alekzonder/tariboy/internal/migrate"
)

// timeLayout is the stored time format of the daemon (store.TimeLayout): UTC
// with nine fractional digits, so text order is time order. A test pins it.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// FormatTime returns t in the stored time format, converted to UTC. It equals
// store.FormatTime; the module cannot import the store.
func FormatTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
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
