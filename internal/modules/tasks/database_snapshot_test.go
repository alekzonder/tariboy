package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestDatabaseSnapshotDuringWrite(t *testing.T) {
	t.Parallel()
	work := filepath.Join(t.TempDir(), "Tasks ' +#%?&")
	dir := filepath.Join(t.TempDir(), "Copy ' +#%?&")
	for _, path := range []string{work, dir} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	db := openTestDatabase(t, work)
	// Keep the row and a counter higher than the last surviving ID in WAL.
	if _, err := db.writer.Exec(`
		PRAGMA wal_autocheckpoint=0;
		PRAGMA wal_checkpoint(TRUNCATE);
		UPDATE goal_owner_epoch SET generation=17;
		INSERT INTO goal_owners VALUES ('worker','0123456789abcdef0123456789abcdef',2,5,9007199254740993,'ended');
		INSERT INTO task_agent_goals VALUES ('worker','00123','now');
		INSERT INTO task_mail_close_outbox(id,request,created_at,next_attempt_at)
		VALUES (1,'committed','now','now'),(9007199254740993,'deleted','now','now');
		DELETE FROM task_mail_close_outbox WHERE id>1;`); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(db.path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("missing WAL writes: %v, %v", info, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tx, err := db.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE task_mail_close_outbox SET request='pending'"); err != nil {
		t.Fatal(err)
	}
	const query = "SELECT request FROM task_mail_close_outbox"
	var request string
	if err := db.reader.QueryRowContext(ctx, query).Scan(&request); err != nil || request != "committed" {
		t.Fatalf("reader during write: %q, %v", request, err)
	}
	path, err := db.snapshot(ctx, dir)
	if err != nil || path != filepath.Join(dir, "tasks.db") {
		t.Fatalf("snapshot during write: %q, %v", path, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	checkSchemaRows(t, db.reader, query, "pending")
	rejectSnapshot(t, db, dir)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("snapshot directory: %v, %v", entries, err)
	}
	copyDB := openTestDatabase(t, dir)
	checkSchemaRows(t, copyDB.reader, query, "committed")
	checkSchemaRows(t, copyDB.reader, "SELECT generation FROM goal_owner_epoch", "17")
	checkSchemaRows(t, copyDB.reader, `SELECT json_array(agent,current_task_key,completion_seq,completion_id)
		FROM goal_owners JOIN task_agent_goals USING(agent)`, `["worker","00123",9007199254740993,"ended"]`)
	checkSchemaRows(t, copyDB.reader, "SELECT seq FROM sqlite_sequence WHERE name='task_mail_close_outbox'", "9007199254740993")
	const objects = "SELECT sql FROM sqlite_schema WHERE type IN ('index','trigger') AND sql IS NOT NULL ORDER BY name"
	checkSchemaRows(t, copyDB.reader, objects, schemaRows(t, db.reader, objects)...)
	checkSchemaRows(t, copyDB.reader, "PRAGMA integrity_check", "ok")
	checkSchemaRows(t, copyDB.reader, "PRAGMA foreign_key_check")
}

func rejectSnapshot(t *testing.T, db *database, dir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if path, err := db.snapshot(ctx, dir); err == nil || path != "" {
		t.Fatalf("snapshot accepted %q: %q, %v", dir, path, err)
	}
}

func TestDatabaseSnapshotRejectsInvalidDestination(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	dir := privateDatabaseDir(t)
	rejectSnapshot(t, db, "relative")
	rejectSnapshot(t, db, filepath.Join(dir, "missing"))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, link+"/")
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, dir)
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(dir, "unrelated")
	if err := os.WriteFile(unrelated, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, unrelated)
	rejectSnapshot(t, db, dir)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("destination changed: %v, %v", entries, err)
	}
	// VACUUM INTO normally accepts an existing zero-length file.
	target := filepath.Join(privateDatabaseDir(t), "tasks.db")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, filepath.Dir(target))
	if info, err := os.Lstat(target); err != nil || info.Size() != 0 {
		t.Fatalf("empty file changed: %v, %v", info, err)
	}
	target = filepath.Join(privateDatabaseDir(t), "tasks.db")
	if err := os.Symlink(unrelated, target); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, filepath.Dir(target))
	if info, err := os.Lstat(target); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink changed: %v, %v", info, err)
	}
	if data, err := os.ReadFile(unrelated); err != nil || string(data) != "keep" {
		t.Fatalf("unrelated file changed: %q, %v", data, err)
	}
}

func TestDatabaseSnapshotRequiresOriginalSource(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	dir := privateDatabaseDir(t)
	if err := os.Rename(db.path, db.path+".old"); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, dir)
	if _, err := os.Stat(db.path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source recreated: %v", err)
	}
	if err := os.WriteFile(db.path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	rejectSnapshot(t, db, dir)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("snapshot left files: %v, %v", entries, err)
	}
}

func TestDatabaseSnapshotCancellation(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	canceled, stop := context.WithCancel(t.Context())
	stop()
	if path, err := db.snapshot(canceled, privateDatabaseDir(t)); !errors.Is(err, context.Canceled) || path != "" {
		t.Fatalf("already canceled snapshot: %q, %v", path, err)
	}
	for _, replace := range []bool{false, true} {
		dir := privateDatabaseDir(t)
		ctx, cancel := context.WithCancel(t.Context())
		path, err := db.snapshotWith(ctx, dir, func(ctx context.Context, source *sql.DB, path string) error {
			cancel()
			if replace {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			return vacuumInto(ctx, source, path)
		})
		cancel()
		if !errors.Is(err, context.Canceled) || path != "" {
			t.Fatalf("canceled snapshot: %q, %v", path, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "tasks.db"))
		if replace && (err != nil || string(data) != "keep") || !replace && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("replacement=%v: %q, %v", replace, data, err)
		}
	}
}

func TestDatabaseCloseDrainsSnapshot(t *testing.T) {
	t.Parallel()
	db := openTestDatabase(t, privateDatabaseDir(t))
	dir := privateDatabaseDir(t)
	closed := make(chan error, 1)
	var source *sql.DB
	_, err := db.snapshotWith(t.Context(), dir, func(ctx context.Context, conn *sql.DB, path string) error {
		source = conn
		var timeout int
		if err := source.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil {
			return err
		}
		if timeout != 5000 || source.Stats().MaxOpenConnections != 1 {
			t.Fatalf("snapshot pool: timeout=%d, stats=%+v", timeout, source.Stats())
		}
		go func() { closed <- db.Close() }()
		if !testutil.WaitFor(5*time.Second, func() bool {
			db.mu.Lock()
			defer db.mu.Unlock()
			return db.closed
		}) {
			t.Fatal("close did not begin")
		}
		rejectSnapshot(t, db, privateDatabaseDir(t))
		if db.writer.Ping() != nil || db.reader.Ping() != nil {
			t.Fatal("pools closed during snapshot")
		}
		return vacuumInto(ctx, source, path)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if source.Ping() == nil || db.writer.Ping() == nil || db.reader.Ping() == nil {
		t.Fatal("database still open after shutdown")
	}
	rejectSnapshot(t, db, privateDatabaseDir(t))
}
