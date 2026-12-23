// Package store owns the private SQLite database of a Tasks provider.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"syscall"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed migrations/sqlite/*.sql
var migrations embed.FS

func Open(path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err = f.Chmod(0600); err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	// Serialize all task decisions, including readers of the delivery queue.
	db.SetMaxOpenConns(1)
	files, err := fs.Sub(migrations, "migrations/sqlite")
	if err == nil {
		err = migrate(db, files)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("tasks migration: %w", err)
	}
	return &Store{DB: db}, nil
}

func migrate(db *sql.DB, files fs.FS) error {
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	q := goqu.New("sqlite3", db)
	var name string
	nonempty, err := q.From("sqlite_schema").Prepared(true).Select("name").Limit(1).ScanVal(&name)
	if err != nil {
		return err
	}
	if nonempty {
		if err = checkHistory(q, provider.ListSources()); err != nil {
			return err
		}
	}
	_, err = provider.Up(context.Background())
	if err != nil {
		return err
	}
	// A goose version alone cannot identify another application's schema.
	_, err = q.From("tasks", "queues", "comments", "deliveries", "goal_state", "owners", "access", "waiting", "statuses", "requests").
		Select("tasks.version", "queues.model", "comments.author", "deliveries.sent", "goal_state.data").
		Prepared(true).Where(goqu.L("0")).Executor().Exec()
	return err
}

func checkHistory(db *goqu.Database, sources []*goose.Source) error {
	rows, err := db.From(goose.DefaultTablename).Prepared(true).Select("version_id", "is_applied").
		Order(goqu.C("id").Asc()).Executor().Query()
	if err != nil {
		return fmt.Errorf("incompatible tasks database: %w", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var version int64
		var applied bool
		if err = rows.Scan(&version, &applied); err != nil {
			return err
		}
		if n > len(sources) || version > sources[len(sources)-1].Version {
			return errors.New("tasks database newer than binary or incompatible")
		}
		if !applied || n == 0 && version != 0 || n > 0 && version != sources[n-1].Version {
			return errors.New("incompatible tasks migration history")
		}
		n++
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if n == 0 {
		return errors.New("empty tasks migration history")
	}
	return nil
}

func (s *Store) begin(ctx context.Context) (*goqu.TxDatabase, error) {
	return goqu.New("sqlite3", s.DB).BeginTx(ctx, nil)
}
