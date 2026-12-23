package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
)

func TestOwnership(t *testing.T) {
	base := filepath.Join(t.TempDir(), "db?#")
	store, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(base); !errors.Is(err, ErrOwned) {
		t.Fatalf("second owner: %v", err)
	}
	if err := paths.EnsureFormat(base); err != nil {
		t.Fatal(err)
	}
	if store.DB.Stats().MaxOpenConnections != 1 {
		t.Fatal("expected one connection")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
}

func TestRefuseUnversionedStorage(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "config.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(base); err == nil {
		t.Fatal("accepted old storage")
	}
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 1 {
		t.Fatalf("modified root %v %v", entries, err)
	}
}

func TestFailedOpenReleasesLock(t *testing.T) {
	base := t.TempDir()
	if err := paths.EnsureFormat(base); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "core.db")
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(base); err == nil {
		t.Fatal("accepted invalid database")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	store, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
}

func TestRollback(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	failure := errors.New("abort")
	err = store.Update(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.Exec("CREATE TABLE example (id INTEGER PRIMARY KEY)"); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("CREATE TABLE example (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
}

func TestCancelBeforeCommit(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.DB.Exec("CREATE TABLE example(id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = s.Update(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO example VALUES(1)"); err != nil {
			t.Fatal(err)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
		t.Fatal(err)
	}
	check, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	var n int
	if err := s.DB.QueryRowContext(check, "SELECT count(*) FROM example").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
