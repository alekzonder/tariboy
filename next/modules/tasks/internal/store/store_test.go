package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
)

func openDB(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DB.Close() })
	return s
}

func TestMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	s := openDB(t, path)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	if _, err = s.DB.Exec("INSERT INTO owners(queue, name, instance) VALUES('NO','a','i')"); err == nil {
		t.Fatal("missing foreign key")
	}
	if _, err = s.DB.Exec("INSERT INTO queues(prefix) VALUES('DEV')"); err != nil {
		t.Fatal(err)
	}
	task := create(t, s, "", "")
	run(t, s, customer, "comment", Input{Key: task.Key, Text: "kept"})
	s.DB.Close()
	s = openDB(t, path)
	files := fstest.MapFS{}
	entries, err := migrations.ReadDir("migrations/sqlite")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, err := migrations.ReadFile("migrations/sqlite/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = &fstest.MapFile{Data: data}
	}
	step := &fstest.MapFile{Data: []byte("-- +goose Up\nDELETE FROM comments;\nBAD QUERY;\n")}
	files["99999_step.sql"] = step
	if err = migrate(s.DB, files); err == nil {
		t.Fatal("invalid migration succeeded")
	}
	step.Data = []byte("-- +goose Up\nALTER TABLE queues ADD COLUMN extra TEXT DEFAULT 'ok';\n")
	if err = migrate(s.DB, files); err != nil {
		t.Fatal(err)
	}
	history := run(t, s, customer, "comments", Input{Key: task.Key}).([]Comment)
	if len(history) != 1 || history[0].Text != "kept" {
		t.Fatal(history)
	}
	var extra string
	if err = s.DB.QueryRow("SELECT extra FROM queues WHERE prefix='DEV'").Scan(&extra); err != nil || extra != "ok" {
		t.Fatal(extra, err)
	}
	s.DB.Close()
	if _, err = Open(path); err == nil {
		t.Fatal("accepted future schema")
	}
}

func TestRankUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := migrations.ReadFile("migrations/sqlite/00001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = migrate(db, fstest.MapFS{"00001_initial.sql": {Data: first}}); err != nil {
		t.Fatal(err)
	}
	old := &Store{DB: db}
	run(t, old, customer, "queue-create", Input{Queue: "DEV"})
	for _, n := range []int64{2, 1} {
		run(t, old, customer, "create", Input{Queue: "DEV", Title: "task", Importance: &n})
	}
	db.Close()
	s := openDB(t, path)
	for _, index := range []string{"ranked", "assignments"} {
		var desc int
		err := s.DB.QueryRow(`SELECT "desc" FROM pragma_index_xinfo(?) WHERE name='importance'`, index).Scan(&desc)
		if err != nil || desc != 0 {
			t.Errorf("%s: desc=%d, err=%v", index, desc, err)
		}
	}
	rows := run(t, s, customer, "list", Input{}).([]Task)
	if len(rows) != 2 || rows[0].Key != "DEV-2" || rows[0].Importance != 1 || rows[0].Version != 1 ||
		rows[1].Key != "DEV-1" || rows[1].Importance != 2 || rows[1].Version != 1 {
		t.Fatal(rows)
	}
}

func TestForeignHistory(t *testing.T) {
	for _, stmt := range []string{"DROP TABLE goose_db_version", "DELETE FROM goose_db_version WHERE version_id=0", "UPDATE goose_db_version SET is_applied=false", "DROP TABLE tasks"} {
		t.Run(stmt, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tasks.db")
			s := openDB(t, path)
			if _, err := s.DB.Exec(stmt); err != nil {
				t.Fatal(err)
			}
			s.DB.Close()
			if _, err := Open(path); err == nil {
				t.Fatal("accepted incompatible history")
			}
		})
	}
}

func TestRefuseSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "other")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tasks.db")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(path); err == nil {
		s.DB.Close()
		t.Fatal("opened unrelated file")
	}
}

func TestIgnoreHostMigrations(t *testing.T) {
	t.Cleanup(goose.ResetGlobalMigrations)
	goose.AddNamedMigrationContext("99999_host.go", func(context.Context, *sql.Tx) error {
		return errors.New("host migration ran on tasks database")
	}, nil)
	openDB(t, filepath.Join(t.TempDir(), "tasks.db"))
}
