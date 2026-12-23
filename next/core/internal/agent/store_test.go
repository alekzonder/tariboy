package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

func TestState(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := Open(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a := Agent{Config: Config{Name: "bob", Image: "demo", Harness: "stub"}, Digest: "ab"}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err == nil {
		t.Fatal("duplicate")
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error {
		return Remove(ctx, tx, "bob")
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "bob"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err == nil {
		t.Fatal("reused name during cleanup")
	}
}

func TestRunningConfigReservesRoomToStop(t *testing.T) {
	t.Parallel()
	a := Agent{Running: true}
	a.Prompt = "x"
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	a.Prompt = strings.Repeat("x", storage.PageBytes-len(data)-1)
	if _, err := encode(a); err == nil {
		t.Fatal("configuration cannot fit when running changes to false")
	}
}

func TestLegacyInteractiveAgent(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := Open(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.DB.Exec("INSERT INTO agents(name,config) VALUES('bob',?)", []byte(`{"name":"bob","harness":"stub","image":"demo","interactive":true,"running":true}`))
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.Get(t.Context(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.List(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	page, err := s.ListPage(t.Context(), "")
	if err != nil || len(page) != 1 {
		t.Fatal(page, err)
	}
	for _, got := range []Agent{a, list[0], page[0]} {
		if got.ExecutionMode != "tmux" || got.SessionPolicy != "fresh" || !got.Running {
			t.Fatal(got)
		}
	}
}

func legacyStore(t *testing.T) (*storage.Store, *Store) {
	t.Helper()
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := Open(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	return db, s
}

func TestLegacyAgentStopAtPageLimit(t *testing.T) {
	ctx := t.Context()
	db, s := legacyStore(t)
	for interactive, want := range map[bool]string{true: "tmux", false: "exec"} {
		legacy := Agent{Config: Config{Name: "bob", Image: "demo", Harness: "codex", Interactive: interactive, Prompt: "x"}, Digest: "ab", Running: true}
		data, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		legacy.Prompt = strings.Repeat("x", storage.PageBytes-len(data)-2)
		data, err = json.Marshal(legacy)
		if err != nil || len(data) != storage.PageBytes-3 {
			t.Fatal(len(data), err)
		}
		if _, err = db.DB.Exec("INSERT OR REPLACE INTO agents(name,config) VALUES('bob',?)", data); err != nil {
			t.Fatal(err)
		}
		a, err := s.Get(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		if a.ExecutionMode != want {
			t.Fatal(a.ExecutionMode)
		}
		a.Running = false
		if err = db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, a) }); err != nil {
			t.Fatal(err)
		}
		page, err := s.ListPage(ctx, "")
		if err != nil || len(page) != 1 || page[0].Running || page[0].ExecutionMode != a.ExecutionMode || page[0].SessionPolicy != "fresh" || page[0].Prompt != a.Prompt {
			t.Fatal("stopped row failed to round-trip", err)
		}
		data, err = json.Marshal(page)
		if err != nil || len(data) > storage.PageBytes {
			t.Fatal("page too large", len(data), err)
		}
	}
}

func TestLegacyAgentPageBudget(t *testing.T) {
	db, s := legacyStore(t)
	for _, name := range []string{"a", "b"} {
		row := Agent{Config: Config{Name: name, Harness: "stub", Image: "demo", Prompt: "x"}}
		data, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		row.Prompt = strings.Repeat("x", storage.PageBytes/2-len(data)-1)
		data, err = json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.DB.Exec("INSERT INTO agents(name,config) VALUES(?,?)", name, data); err != nil {
			t.Fatal(err)
		}
	}
	after := ""
	for _, want := range []string{"a", "b"} {
		page, err := s.ListPage(t.Context(), after)
		if err != nil || len(page) != 1 || page[0].Name != want {
			t.Fatal(len(page), err)
		}
		after = page[0].Name
	}
}

func TestExplicitModesSurviveCompactEncoding(t *testing.T) {
	for _, c := range []Config{{ExecutionMode: "tmux", SessionPolicy: "fresh"}, {ExecutionMode: "session", SessionPolicy: "persistent"}} {
		data, err := encode(Agent{Config: c})
		if err != nil {
			t.Fatal(err)
		}
		var got Agent
		if err = json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		got.SetDefaults()
		if got.ExecutionMode != c.ExecutionMode || got.SessionPolicy != c.SessionPolicy {
			t.Fatal(got)
		}
	}
}

func TestPersistentSessionAtPageLimit(t *testing.T) {
	db, s := legacyStore(t)
	ctx := t.Context()
	a := Agent{Running: true, Config: Config{Name: "bob", Image: "demo", Harness: "codex", ExecutionMode: "session", SessionPolicy: "persistent", Prompt: "x"}}
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	a.Prompt = strings.Repeat("x", storage.PageBytes-len(data)-2-(6*1024+64))
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	a.Running = false
	a.SessionID = strings.Repeat("<", 1024)
	a.ResetRequired = true
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListPage(ctx, "")
	if err != nil || len(page) != 1 || !page[0].ResetRequired || page[0].Running || page[0].SessionID != a.SessionID || page[0].Prompt != a.Prompt {
		t.Fatal("session did not round-trip", err)
	}
}

func TestLegacyInstances(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec(`CREATE TABLE agents(name TEXT PRIMARY KEY, config BLOB);
	INSERT INTO agents VALUES ('one','{}'),('two','{}')`); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		t.Helper()
		var instance string
		if err := db.DB.QueryRow("SELECT instance FROM agents WHERE name=?", name).Scan(&instance); err != nil {
			t.Fatal(err)
		}
		return instance
	}
	if _, err := Open(db.DB); err != nil {
		t.Fatal(err)
	}
	first := read("one")
	if first == "" || read("two") == first {
		t.Fatal("missing or shared instance")
	}
	if _, err := Open(db.DB); err != nil {
		t.Fatal(err)
	}
	if read("one") != first {
		t.Fatal("instance lost on restart")
	}
}
