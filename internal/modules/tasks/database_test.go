package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestDatabasePrivateModes(t *testing.T) {
	// Change the process umask only in a dedicated test subprocess.
	if os.Args[len(os.Args)-1] != "umask-child" {
		t.Parallel()
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDatabasePrivateModes$", "--", "umask-child")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("umask subprocess: %v\n%s", err, output)
		}
		return
	}
	t.Run("022", func(t *testing.T) { checkDatabasePrivateModes(t, 0o022) })
	t.Run("0400", func(t *testing.T) { checkDatabasePrivateModes(t, 0o400) })
}

func checkDatabasePrivateModes(t *testing.T, mask int) {
	workdir := privateDatabaseDir(t)
	path := filepath.Join(workdir, "tasks.db")
	snapshotDirs := []string{privateDatabaseDir(t), privateDatabaseDir(t)}
	previous := syscall.Umask(mask)
	defer syscall.Umask(previous)
	for _, dir := range snapshotDirs {
		db := openTestDatabase(t, workdir)
		for _, suffix := range []string{"", "-wal", "-shm"} {
			info, err := os.Lstat(path + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode() != 0o600 {
				t.Errorf("%s mode = %v, want 0600", info.Name(), info.Mode())
			}
		}
		snapshot, err := db.snapshot(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if info, err := os.Lstat(snapshot); err != nil || info.Mode() != 0o600 {
			t.Fatalf("snapshot = %v, %v, want mode 0600", info, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func privateDatabaseDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "workdir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func openTestDatabase(t *testing.T, dir string) *database {
	t.Helper()
	db, err := openDatabase(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func checkDatabaseSettings(t *testing.T, ctx context.Context, conn *sql.Conn, queryOnly string) {
	t.Helper()
	for pragma, want := range map[string]string{
		"journal_mode": "wal", "busy_timeout": "5000", "foreign_keys": "1", "query_only": queryOnly,
	} {
		var got string
		if err := conn.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %s, want %s", pragma, got, want)
		}
	}
}

func TestDatabaseReaders(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	if db.writer.Stats().MaxOpenConnections != 1 || db.reader.Stats().MaxOpenConnections != 4 {
		t.Fatalf("pool limits: writer %+v, reader %+v", db.writer.Stats(), db.reader.Stats())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	writer, err := db.writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	checkDatabaseSettings(t, ctx, writer, "0")
	if _, err := writer.ExecContext(ctx, "INSERT INTO task_event_cursor VALUES ('test', 1)"); err != nil {
		t.Fatal(err)
	}
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE task_event_cursor SET seq=2"); err != nil {
		t.Fatal(err)
	}

	// Keep every reader pinned while the only writer holds an uncommitted update.
	var readers [4]*sql.Conn
	for i := range readers {
		conn, err := db.reader.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		readers[i] = conn
		defer conn.Close()
		checkDatabaseSettings(t, ctx, conn, "1")
		var value int
		if err := conn.QueryRowContext(ctx, "SELECT seq FROM task_event_cursor").Scan(&value); err != nil || value != 1 {
			t.Fatalf("reader %d during write: got %d, %v, want 1", i, value, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for i, conn := range readers {
		var value int
		if err := conn.QueryRowContext(ctx, "SELECT seq FROM task_event_cursor").Scan(&value); err != nil || value != 2 {
			t.Fatalf("reader %d after commit: got %d, %v, want 2", i, value, err)
		}
		if _, err := conn.ExecContext(ctx, "PRAGMA query_only=OFF"); err != nil {
			t.Fatal(err)
		}
		checkDatabaseSettings(t, ctx, conn, "0")
		_, err := conn.ExecContext(ctx, "INSERT INTO task_event_cursor VALUES ('test', 3)")
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_READONLY {
			t.Errorf("reader %d write: got %v, want SQLITE_READONLY", i, err)
		}
	}
}

func TestDatabaseReopensExactPath(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	alias := filepath.Join(t.TempDir(), "prefix")
	if err := os.Symlink(parent, alias); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(alias, "Tasks ' +#%?&")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db := openTestDatabase(t, dir)
	if _, err := db.writer.Exec("INSERT INTO task_event_cursor VALUES ('test', 42)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db.writer.Ping() == nil || db.reader.Ping() == nil {
		t.Fatal("closed database still serves connections")
	}
	reopened := openTestDatabase(t, dir)
	var value int
	if err := reopened.reader.QueryRow("SELECT seq FROM task_event_cursor").Scan(&value); err != nil || value != 42 {
		t.Fatalf("reopened reader: got %d, %v, want 42", value, err)
	}
	expected := filepath.Join(dir, "tasks.db")
	info, err := os.Lstat(expected)
	if err != nil || db.path != expected || !os.SameFile(info, db.file) || !os.SameFile(info, reopened.file) {
		t.Fatalf("database path or identity changed: got %q, want %q (%v)", db.path, expected, err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected files at unescaped prefix: %v, %v", entries, err)
	}
}

func rejectDatabase(t *testing.T, dir string) {
	t.Helper()
	if db, err := openDatabase(dir); err == nil {
		db.Close()
		t.Fatalf("opened unsafe database under %q", dir)
	}
}

func TestDatabaseRejectsUnsafeWorkdirs(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(cwd, dir)
	if err != nil {
		t.Fatal(err)
	}
	rejectDatabase(t, rel)
	rejectDatabase(t, dir+"/../workdir")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	rejectDatabase(t, link)
	rejectDatabase(t, link+"/")
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	rejectDatabase(t, dir)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("workdir changed: %v, %v", entries, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	openTestDatabase(t, dir)
}

func TestDatabaseRejectsUnsafeFilesBeforeSQLite(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"tasks.db", "tasks.db-wal", "tasks.db-shm", "tasks.db-journal"} {
		for _, kind := range []string{"symlink", "hardlink", "directory", "permissions"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				dir := privateDatabaseDir(t)
				target := filepath.Join(t.TempDir(), "target")
				if err := os.WriteFile(target, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				main := filepath.Join(dir, "tasks.db")
				path := filepath.Join(dir, name)
				if main != path {
					if err := os.WriteFile(main, nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var err error
				switch kind {
				case "symlink":
					err = os.Symlink(target, path)
				case "hardlink":
					err = os.Link(target, path)
				case "directory":
					err = os.Mkdir(path, 0o700)
				case "permissions":
					if err = os.WriteFile(path, nil, 0o600); err == nil {
						err = os.Chmod(path, 0o640)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				before, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				rejectDatabase(t, dir)
				after, err := os.Lstat(path)
				if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() {
					t.Fatalf("unsafe file changed: %v, %v", after, err)
				}
				if info, err := os.Stat(target); err != nil || info.Size() != 0 {
					t.Fatalf("target changed: %v, %v", info, err)
				}
				if main != path {
					if info, err := os.Stat(main); err != nil || info.Size() != 0 {
						t.Fatalf("main database changed: %v, %v", info, err)
					}
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				openTestDatabase(t, dir)
			})
		}
	}
}

func TestDatabaseRejectsOrphanSidecars(t *testing.T) {
	t.Parallel()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		dir := privateDatabaseDir(t)
		path := filepath.Join(dir, "tasks.db")
		if err := os.WriteFile(path+suffix, []byte("recover"), 0o600); err != nil {
			t.Fatal(err)
		}
		rejectDatabase(t, dir)
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("main database created next to %s: %v", suffix, err)
		}
		if data, err := os.ReadFile(path + suffix); err != nil || string(data) != "recover" {
			t.Fatalf("orphan %s changed: %q, %v", suffix, data, err)
		}
		if err := os.Remove(path + suffix); err != nil {
			t.Fatal(err)
		}
		openTestDatabase(t, dir)
	}
}

func TestDatabaseReopensAfterMigrationFailure(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	migrations := fstest.MapFS{
		"migrations/0001_test.sql": {Data: []byte("CREATE TABLE task_queues (value INTEGER); INVALID SQL;")},
	}
	db, err := openDatabaseWithMigrations(dir, migrations)
	if err == nil {
		db.Close()
		t.Fatal("invalid migration succeeded")
	}
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		t.Fatalf("lost migration error: %v", err)
	}
	openTestDatabase(t, dir)
}

// After the writer creates schema_migrations, hide its path from the reader.
type missingReaderPath struct {
	fstest.MapFS
	alias string
}

func (m missingReaderPath) ReadDir(string) ([]fs.DirEntry, error) {
	return nil, os.Remove(m.alias)
}

func TestDatabaseClosesWriterOnReaderFailure(t *testing.T) {
	t.Parallel()
	dir := privateDatabaseDir(t)
	alias := filepath.Join(t.TempDir(), "prefix")
	if err := os.Symlink(filepath.Dir(dir), alias); err != nil {
		t.Fatal(err)
	}
	db, err := openDatabaseWithMigrations(filepath.Join(alias, filepath.Base(dir)), missingReaderPath{alias: alias})
	if err == nil {
		db.Close()
		t.Fatal("reader connected after its path disappeared")
	}
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_CANTOPEN {
		t.Fatalf("lost reader error: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tasks.db-wal")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("writer did not close the WAL: %v", err)
	}
	openTestDatabase(t, dir)
}
