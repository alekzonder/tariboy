package aiproxy

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/sqlite3"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"
)

//go:embed migrations/sqlite/*.sql
var migrations embed.FS

type proxyDB struct {
	*goqu.Database
	io.Closer
}

func database(base string) (*proxyDB, error) {
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(base); err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("proxy needs a private directory")
	}
	path := filepath.Join(base, "proxy.db")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		err = f.Close()
	}
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("proxy needs a private database")
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("proxy migration: %w", err)
	}
	return &proxyDB{goqu.New("sqlite3", db), db}, nil
}

func migrate(db *sql.DB) error {
	files, err := fs.Sub(migrations, "migrations/sqlite")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	ctx := context.Background()
	current, target, err := provider.GetVersions(ctx)
	if err != nil {
		return err
	}
	if current > target {
		return fmt.Errorf("proxy database version %d newer than supported version %d", current, target)
	}
	_, err = provider.Up(ctx)
	return err
}

func (db *proxyDB) scan(ctx context.Context, query *goqu.SelectDataset, dest ...any) error {
	stmt, args, err := query.Prepared(true).ToSQL()
	if err != nil {
		return err
	}
	return db.QueryRowContext(ctx, stmt, args...).Scan(dest...)
}

// HasRoutes checks for the per-run routing schema without creating or migrating state.
func HasRoutes(base string) (bool, error) {
	path := filepath.Join(base, "proxy.db")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("cannot check proxy database")
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	if err != nil {
		return false, err
	}
	defer db.Close()
	q := goqu.New("sqlite3", db).From(goqu.L("pragma_table_info(?)", "leases")).Where(goqu.Ex{"name": "routes"})
	var name string
	return q.Prepared(true).Select("name").ScanVal(&name)
}
