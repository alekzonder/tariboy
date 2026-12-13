package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// snapshot is for the process module after import. Embedded Tasks is
// already included in the core backup.
func (db *database) snapshot(ctx context.Context, dir string) (string, error) {
	return db.snapshotWith(ctx, dir, vacuumInto)
}

func vacuumInto(ctx context.Context, source *sql.DB, path string) error {
	_, err := source.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

func (db *database) snapshotWith(ctx context.Context, dir string, copyInto func(context.Context, *sql.DB, string) error) (string, error) {
	db.mu.Lock()
	if db.closed {
		db.mu.Unlock()
		return "", os.ErrClosed
	}
	db.snapshots.Add(1)
	db.mu.Unlock()
	defer db.snapshots.Done()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := db.checkSnapshotSource(); err != nil {
		return "", err
	}
	return writeSnapshot(dir, func(path string) error {
		// VACUUM INTO needs write access to the output. mode=rw avoids
		// creating a missing source or taking the service's single writer.
		dsn := "file:" + url.PathEscape(db.path) + "?mode=rw&_pragma=busy_timeout(5000)"
		source, err := sql.Open("sqlite", dsn)
		if err != nil {
			return err
		}
		source.SetMaxOpenConns(1)
		if err := errors.Join(copyInto(ctx, source, path), source.Close()); err != nil {
			return fmt.Errorf("copy tasks database: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return db.checkSnapshotSource()
	})
}

func (db *database) checkSnapshotSource() error {
	if err := checkPrivateDirectory(filepath.Dir(db.path)); err != nil {
		return err
	}
	current, err := checkDatabaseFiles(db.path)
	if err != nil {
		return err
	}
	if !os.SameFile(db.file, current) {
		return errors.New("tasks database missing or replaced")
	}
	return nil
}

func writeSnapshot(dir string, write func(string) error) (string, error) {
	if err := checkPrivateDirectory(dir); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", errors.New("tasks snapshot directory must be empty")
	}
	path := filepath.Join(dir, "tasks.db")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	// Pin the inode until cleanup so a replacement cannot reuse it.
	defer f.Close()
	created, err := f.Stat()
	if err != nil {
		return "", err
	}
	if err = f.Chmod(0o600); err == nil {
		err = write(path)
	}
	current, statErr := os.Lstat(path)
	if !os.SameFile(created, current) {
		return "", errors.Join(err, statErr, errors.New("tasks snapshot missing or replaced"))
	}
	if err != nil {
		return "", errors.Join(err, os.Remove(path))
	}
	return path, nil
}
