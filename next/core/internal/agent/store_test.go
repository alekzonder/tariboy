package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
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
	s := New(db.DB)
	ctx := context.Background()
	a := Agent{Config: Config{Name: "bob", Image: "demo", Harness: "stub"}, Digest: "ab"}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err == nil {
		t.Fatal("duplicate")
	}
	if err := s.Forget(ctx, a.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, a.Name); err != nil {
		t.Fatal("forgot live agent", err)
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
	if pending, err := s.Removing(ctx, a.Name); err != nil || !pending {
		t.Fatal("missing cleanup marker", err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, a) }); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("updated agent during cleanup", err)
	}
	if err := s.Forget(ctx, a.Name); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal("name unavailable after cleanup", err)
	}
}

func TestRevokedGrantsStayRevokedUntilEnd(t *testing.T) {
	t.Parallel()
	db, _ := legacyStore(t)
	ctx := t.Context()
	a := Agent{Config: Config{Name: "bob", Capabilities: []string{"mail", "sample.run"}}}
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	check := func(want ...string) {
		t.Helper()
		if got, err := LiveGrants(ctx, db.DB, a.Name); err != nil || !slices.Equal(got, want) {
			t.Fatalf("live grants = %v, %v, want %v", got, err, want)
		}
	}
	edit := func(caps ...string) {
		t.Helper()
		a.Capabilities = caps
		if err := db.Update(ctx, func(tx *sql.Tx) error {
			if err := LimitGrants(ctx, tx, a); err != nil {
				return err
			}
			return Save(ctx, tx, a)
		}); err != nil {
			t.Fatal(err)
		}
	}
	edit("mail", "other.run")
	check("mail")
	edit("sample.run")
	check()
	edit("mail", "sample.run")
	check()
	if err := db.Update(ctx, func(tx *sql.Tx) error { return EndGrants(ctx, tx, a.Name) }); err != nil {
		t.Fatal(err)
	}
	check("mail", "sample.run")
}

func TestNameBoundaries(t *testing.T) {
	t.Parallel()
	if !Valid("a") || !Valid("a-0_"+strings.Repeat("b", 59)) {
		t.Fatal("rejected valid agent name")
	}
	for _, name := range []string{"", "A", "1a", "a/b", "a\n", strings.Repeat("a", 64)} {
		if Valid(name) {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestSavedSessionConflicts(t *testing.T) {
	t.Parallel()
	a := Agent{Config: Config{Harness: "opencode"}, Digest: "new"}
	for _, tc := range []struct{ harness, digest, policy, want string }{
		{"codex", "old", "persistent", "harness"},
		{"opencode", "old", "persistent", "image digest"},
		{"opencode", "new", "persistent", "working directory"},
		{"codex", "old", "fresh", ""},
	} {
		a.SavedSession = &SavedSession{Harness: tc.harness, Digest: tc.digest, CWD: "/other"}
		a.SessionPolicy = tc.policy
		if got := a.SessionConflict(); got != tc.want {
			t.Fatalf("conflict = %q, want %q", got, tc.want)
		}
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
	if err := CheckSize(a); err == nil {
		t.Fatal("configuration cannot fit when running changes to false")
	}
}

func TestLegacyInteractiveAgent(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db.DB)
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
	s := New(db.DB)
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
	threadID := "thread_" + strings.Repeat("a", 36)
	a.Prompt = strings.Repeat("x", storage.PageBytes-len(data)-2-(6*1024+64)-len(`,"current_thread_id":""`)-len(threadID))
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Insert(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	a.Running = false
	a.SessionID = strings.Repeat("<", 1024)
	a.CurrentThreadID = threadID
	a.ResetRequired = true
	if err := db.Update(ctx, func(tx *sql.Tx) error { return Save(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListPage(ctx, "")
	if err != nil || len(page) != 1 || !page[0].ResetRequired || page[0].Running || page[0].CurrentThreadID != threadID || page[0].SessionID != a.SessionID || page[0].Prompt != a.Prompt {
		t.Fatal("session did not round-trip", err)
	}
}

func TestInstanceAfterOlderWriter(t *testing.T) {
	db, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec(`INSERT INTO agents(name,config,instance) VALUES ('existing','{}','fixed');
		INSERT INTO agents(name,config) VALUES ('late','{}')`); err != nil {
		t.Fatal(err)
	}
	var late, existing string
	err = db.DB.QueryRow(`SELECT a.instance,b.instance FROM agents a,agents b
		WHERE a.name='late' AND b.name='existing'`).Scan(&late, &existing)
	if err != nil || late == "" || existing != "fixed" {
		t.Fatal(late, existing, err)
	}
}
