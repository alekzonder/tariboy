package storage

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/storage/migrations/sqlite"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/pressly/goose/v3"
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

func TestMigrateAgentInstances(t *testing.T) {
	for _, schema := range []string{
		"CREATE TABLE agents(name TEXT PRIMARY KEY, config BLOB)",
		"CREATE TABLE agents(name TEXT PRIMARY KEY, config BLOB, instance TEXT)",
	} {
		base := t.TempDir()
		if err := paths.EnsureFormat(base); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", filepath.Join(base, "core.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(schema + "; INSERT INTO agents(name,config) VALUES ('one','{}'),('two',NULL)"); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		read := func() [2]string {
			t.Helper()
			store, err := Open(base)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			var ids [2]string
			if err := store.DB.QueryRow(`SELECT a.instance,b.instance FROM agents a, agents b
				WHERE a.name='one' AND a.config='{}' AND b.name='two' AND b.config IS NULL`).Scan(&ids[0], &ids[1]); err != nil {
				t.Fatal(err)
			}
			return ids
		}
		first := read()
		if first[0] == "" || first[1] == "" || first[0] == first[1] || first != read() {
			t.Fatal("missing, shared or unstable instance", first)
		}
	}
}

func TestRefuseFutureCoreSchema(t *testing.T) {
	base := t.TempDir()
	store, err := Open(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("INSERT INTO goose_db_version(version_id,is_applied) VALUES(999999,1)"); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(base); err == nil {
		s.Close()
		t.Fatal("accepted future core database")
	}
}

func TestAttachmentUpgrade(t *testing.T)      { testUpgrade(t, 3) }
func TestAgentUploadsUpgrade(t *testing.T)    { testUpgrade(t, 6) }
func TestThreadResourcesUpgrade(t *testing.T) { testUpgrade(t, 5) }

func testUpgrade(t *testing.T, version int64) {
	base := t.TempDir()
	if err := paths.EnsureFormat(base); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(base, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := fs.Sub(migrations, "migrations/sqlite")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithDisableGlobalRegistry(true), goose.WithGoMigrations(sqlite.AgentInstance()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), version); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO threads(id,cwd,run,metadata) VALUES('existing','/work','','{}')"); err != nil {
		t.Fatal(err)
	}
	if version == 6 {
		if _, err := db.Exec("INSERT INTO attachments(id,thread_id,principal_id,cwd,size,expires_at,state,files) VALUES('batch','existing','alice','/work',10,1,'pinned','[]')"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(base)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.DB.QueryRow("SELECT count(*) FROM threads LEFT JOIN attachments ON attachments.thread_id = threads.id LEFT JOIN thread_resources r ON r.thread_id=threads.id WHERE threads.id = 'existing' AND threads.archived_at IS NULL").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if version == 6 {
			if err := s.DB.QueryRow("SELECT count(*) FROM attachments WHERE id='batch' AND thread_id='existing' AND state='pinned' AND agent_instance IS NULL").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
