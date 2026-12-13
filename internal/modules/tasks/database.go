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
	goals          *GoalStore
	path           string
	file           os.FileInfo

	mu        sync.Mutex // serializes snapshot admission with shutdown
	closed    bool
	snapshots sync.WaitGroup
}

//go:embed migrations/*.sql
var databaseMigrations embed.FS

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
	goals, err := NewPrivateGoalStore(writer, reader)
	if err != nil {
		return nil, errors.Join(err, reader.Close(), writer.Close())
	}
	db := &database{writer: writer, reader: reader, path: path, file: file, goals: goals}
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

func (p *Process) installationPath(workdir string) (string, bool, error) {
	if p.installation == "" {
		return "", false, errors.New("missing Tasks installation ID")
	}
	if err := checkPrivateDirectory(workdir); err != nil {
		return "", false, err
	}
	path := filepath.Join(workdir, "tasks.db")
	file, err := checkDatabaseFiles(path)
	return path, file != nil, err
}

// openInstallation runs only under the SDK lock. Check the original file
// before SQLite can create tables, replay a journal or apply a foreign WAL.
// The installation row is checkpointed into the main file before publication.
func (p *Process) openInstallation(ctx context.Context, workdir string, core *modkit.Client) (*database, error) {
	path, exists, err := p.installationPath(workdir)
	if err != nil {
		return nil, err
	}
	if !exists {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		refs, err := core.AgentReferences(ctx)
		if err != nil {
			return nil, err
		}
		if refs.Version != "0" {
			return nil, errors.New("missing private Tasks database")
		}
		if err := createInstallation(ctx, workdir, p.installation); err != nil {
			return nil, err
		}
	}
	if before := p.cfg.Hooks.BeforeInstallationCheck; before != nil {
		before(ctx)
	}
	if err := verifyInstallationFile(ctx, path, p.installation); err != nil {
		return nil, err
	}
	db, err := openDatabase(workdir)
	if err != nil {
		return nil, err
	}
	if err := verifyInstallation(ctx, db.reader, p.installation); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func verifyInstallationFile(ctx context.Context, path, id string) error {
	probe, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=ro&immutable=1")
	if err != nil {
		return err
	}
	return errors.Join(verifyInstallation(ctx, probe, id), probe.Close())
}

// Open only an existing installation for interrupted startup. Check the
// checkpointed ID before SQLite can replay a journal, then check the live
// ID as well. Never create a database, migrate, seed or call the core here.
func (p *Process) openStoppingInstallation(ctx context.Context, workdir string) (*sql.DB, error) {
	path, exists, err := p.installationPath(workdir)
	if err != nil || !exists {
		return nil, err
	}
	if err := verifyInstallationFile(ctx, path, p.installation); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+url.PathEscape(path)+"?mode=rw&_pragma=foreign_keys(ON)&_pragma=busy_timeout(250)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := verifyInstallation(ctx, db, p.installation); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func verifyInstallation(ctx context.Context, read *sql.DB, id string) error {
	var found string
	if err := read.QueryRowContext(ctx, "SELECT id FROM installation WHERE singleton=1").Scan(&found); err != nil {
		return fmt.Errorf("read Tasks installation: %w", err)
	}
	if found != id {
		return errors.New("private Tasks installation mismatch")
	}
	return nil
}

// Stage on the same filesystem beside the locked workdir. A crash before
// rename leaves that directory pristine, so another first launch can retry.
func createInstallation(ctx context.Context, workdir, id string) error {
	if err := unusedWorkdir(workdir); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(workdir), ".tasks-init-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	db, err := openDatabase(dir)
	if err != nil {
		return err
	}
	_, err = db.writer.ExecContext(ctx, "INSERT INTO installation(singleton,id) VALUES(1,?)", id)
	if err := errors.Join(err, db.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := unusedWorkdir(workdir); err != nil {
		return err
	}
	if err := os.Rename(db.path, filepath.Join(workdir, "tasks.db")); err != nil {
		return err
	}
	// The core may commit its first reference version immediately after
	// this return. Make the directory entry durable first.
	dirFile, err := os.Open(workdir)
	if err != nil {
		return err
	}
	return errors.Join(dirFile.Sync(), dirFile.Close())
}

func unusedWorkdir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Name() != "module.lock" {
		return errors.New("private Tasks workdir is not empty")
	}
	lock, err := privateDatabaseFile(filepath.Join(dir, "module.lock"))
	if err != nil {
		return err
	}
	if lock == nil || lock.Size() != 0 {
		return errors.New("invalid Tasks workdir lock")
	}
	return nil
}
