package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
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
	seedLegacy(t, db)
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

func seedLegacy(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO queues(prefix,counter) VALUES('DEV',2);
 INSERT INTO tasks(key,queue,title,description,assignee,instance,author,status,rank,importance,created,updated)
 VALUES('DEV-1','DEV','task','','','','customer','open',2,2,'a','a'),
 ('DEV-2','DEV','task','','','','customer','open',2,1,'b','b');
 INSERT INTO comments(key,author,text,created) VALUES('DEV-1','customer','@alice','c')`)
	if err != nil {
		t.Fatal(err)
	}
}

func legacyStore(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files := fstest.MapFS{}
	for _, name := range []string{"00001_initial.sql", "00002_importance.sql"} {
		data, err := migrations.ReadFile("migrations/sqlite/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	if err = migrate(db, files); err != nil {
		t.Fatal(err)
	}
	seedLegacy(t, db)
	return db, path
}

func TestReplyUpgrade(t *testing.T) {
	db, path := legacyStore(t)
	db.Close()
	s := openDB(t, path)
	task := show(t, s, customer, "DEV-1")
	if task.WaitingFor == nil || task.ReplyRequests == nil || len(task.WaitingFor) != 0 || task.Version != 1 || run(t, s, customer, "queues", Input{}).([]Queue)[0].ReplyMode != "semi" {
		t.Fatal(task)
	}
	s.Resolve = func(context.Context, string) (string, error) { return alice.Instance, nil }
	run(t, s, customer, "queue-mode", Input{Queue: "DEV", ReplyMode: "automatic"})
	c := run(t, s, customer, "comment", Input{Key: task.Key, Text: "@alice"}).(Comment)
	s.DB.Close()
	s = openDB(t, path)
	task = show(t, s, customer, task.Key)
	if task.Status != "waiting" || len(task.ReplyRequests) != 1 || task.ReplyRequests[0].CommentID != c.ID || c.ID != 2 {
		t.Fatal(task)
	}
	run(t, s, alice, "comment", Input{Key: task.Key, Text: "ok"})
	if got := show(t, s, customer, task.Key); got.Status != "open" {
		t.Fatal(got)
	}
}

func TestReplyLegacySize(t *testing.T) {
	db, path := legacyStore(t)
	const old = `{"id":2,"key":"DEV-2","queue":"DEV","parent":"","title":"task","description":"","assignee":"","author":"customer","access":["bob"],"status":"open","category":"open","level":"write","priority":"P2","importance":1,"version":1,"created":"b","updated":"2027-01-01T00:00:00.000000000Z"}`
	description := strings.Repeat("x", pageBytes-256-len(old))
	if _, err := db.Exec("UPDATE tasks SET description=?,updated='2027-01-01T00:00:00.000000000Z' WHERE key='DEV-2'", description); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO access VALUES ('DEV-2','bob','id-bob')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s := openDB(t, path)
	if task := show(t, s, customer, "DEV-2"); task.Description != description {
		t.Fatal("description truncated")
	}
	if rows := run(t, s, bob, "list", Input{}).([]Task); len(rows) != 1 || rows[0].Description != description {
		t.Fatal("legacy task not listed")
	}
	run(t, s, customer, "update", Input{Key: "DEV-2", Version: 1, Status: "in_progress"})
	if task := show(t, s, bob, "DEV-2"); task.Status != "in_progress" {
		t.Fatal(task.Status)
	}
}

func TestReplyLegacyReplay(t *testing.T) {
	db, path := legacyStore(t)
	inputs := map[string]Input{
		"create": {Queue: "DEV", Title: "task", RequestID: "first"},
		"access": {Key: "DEV-1", Operation: "add", Agent: "alice", RequestID: "grant"},
	}
	for action, in := range inputs {
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "waiting_for") || strings.Contains(string(body), "reply_mode") {
			t.Fatal(string(body))
		}
		if _, err = db.Exec(`INSERT INTO requests VALUES('',?,?, '{"key":"DEV-1","version":1}')`, in.RequestID, action+":"+string(body)); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s := openDB(t, path)
	for action, in := range inputs {
		task := run(t, s, customer, action, in).(Task)
		if task.Key != "DEV-1" || task.WaitingFor == nil || task.ReplyRequests == nil {
			t.Fatal(task)
		}
	}
}
