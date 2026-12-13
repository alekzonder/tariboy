package tasksmodule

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
	"strings"
	"sync"
	"syscall"

	"github.com/alekzonder/tariboy/internal/modkit"
)

type database struct {
	writer, reader *sql.DB
	path           string
	file           os.FileInfo

	mu        sync.Mutex // serializes snapshot admission with shutdown
	closed    bool
	snapshots sync.WaitGroup
}

//go:embed migrations/*.sql
var databaseMigrations embed.FS

//go:embed triggers.sql
var triggerSQL string

// installTriggers runs once in the importer's final transaction, even for
// an empty installation. Installing these before the data load could reset
// a task's saved owner while its status visits are still missing.
func installTriggers(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, triggerSQL); err != nil {
		return fmt.Errorf("install tasks triggers: %w", err)
	}
	return nil
}

// openDatabase assumes the SDK holds the module workdir lock until Close.
func openDatabase(workdir string) (*database, error) {
	return openDatabaseWithMigrations(workdir, databaseMigrations)
}

func openDatabaseWithMigrations(workdir string, migrations fs.FS) (*database, error) {
	if err := checkPrivateDirectory(workdir); err != nil {
		return nil, err
	}
	path := filepath.Join(workdir, "tasks.db")
	file, err := prepareDatabaseFile(path)
	if err != nil {
		return nil, err
	}
	writer, err := modkit.OpenDB(path, migrations, "migrations")
	if err != nil {
		return nil, fmt.Errorf("open tasks writer: %w", err)
	}
	dsn := "file:" + url.PathEscape(path) + "?mode=ro&_pragma=query_only(1)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
	reader, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open tasks reader: %w", err), writer.Close())
	}
	reader.SetMaxOpenConns(4)
	db := &database{writer: writer, reader: reader, path: path, file: file}
	if err := reader.Ping(); err != nil {
		return nil, errors.Join(fmt.Errorf("connect tasks reader: %w", err), db.Close())
	}
	return db, nil
}

func (db *database) Close() error {
	db.mu.Lock()
	db.closed = true
	db.mu.Unlock()
	db.snapshots.Wait()
	return errors.Join(db.reader.Close(), db.writer.Close())
}

func checkPrivateDirectory(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("tasks database directory must be absolute")
	}
	// Cleaning a symlink followed by .. could select a different directory.
	for part := range strings.SplitSeq(path, string(filepath.Separator)) {
		if part == ".." {
			return errors.New("tasks database directory must not contain a parent path component")
		}
	}
	info, err := os.Lstat(filepath.Clean(path))
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return fmt.Errorf("tasks database requires an owner-only directory: %s", path)
	}
	return nil
}

// SQLite may remove or modify existing journals as soon as it opens the
// database. Validate all of them before opening or creating the main file.
func checkDatabaseFiles(path string) (os.FileInfo, error) {
	main, err := privateDatabaseFile(path)
	if err != nil {
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		sidecar, err := privateDatabaseFile(path + suffix)
		if err != nil {
			return nil, err
		}
		if main == nil && sidecar != nil {
			return nil, fmt.Errorf("tasks database missing with %s present, recovery required", sidecar.Name())
		}
	}
	return main, nil
}

func prepareDatabaseFile(path string) (os.FileInfo, error) {
	main, err := checkDatabaseFiles(path)
	if err != nil || main != nil {
		return main, err
	}
	// SQLite derives WAL and SHM permissions from the main file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	// A restrictive umask can strip owner access during creation.
	if err := f.Chmod(0o600); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	info, err := f.Stat()
	return info, errors.Join(err, f.Close())
}

// privateDatabaseFile returns nil for a missing file.
func privateDatabaseFile(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode() != 0o600 || int(stat.Uid) != os.Geteuid() || stat.Nlink != 1 {
		return nil, fmt.Errorf("tasks database requires an owner-only regular file with one link: %s", path)
	}
	return info, nil
}
