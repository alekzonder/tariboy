package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/store"
)

func TestRestoreRevision(t *testing.T) {
	t.Parallel()
	s, dir := seed(t)
	const exact = 1<<53 + 1
	if _, err := s.DB.Exec("UPDATE agents SET goal_config_revision=? WHERE name='bot'", exact); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if _, err := Build(&archive, s, dir, "bot", Options{}, clk); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		opts := RestoreOptions{NewName: "copy", Force: force}
		if _, err := Restore(bytes.NewReader(archive.Bytes()), s, dir, opts); err != nil {
			t.Fatal(err)
		}
		if a, err := agent.NewStore(s).Get("copy"); err != nil || a.GoalConfigRevision != exact {
			t.Errorf("force=%v restored revision=%d, want %d, err=%v", force, a.GoalConfigRevision, exact, err)
		}
	}
}

func TestRestoreRevisionInvalidSource(t *testing.T) {
	t.Parallel()
	s, dir := seed(t)
	meta, _ := builtMeta(t, s, dir)
	reject := func(t *testing.T, data []byte) {
		t.Helper()
		s, dir := seed(t)
		refs := store.NewAgentReferences(s)
		original := readLocalIdentity(t, s, "bot")
		_, err := Restore(bytes.NewReader(data), s, dir, RestoreOptions{Force: true, References: refs})
		if err == nil || refs.Removing("bot") || readLocalIdentity(t, s, "bot") != original {
			t.Fatalf("invalid source accepted or changed destination: %v", err)
		}
	}
	for label, rows := range map[string][]map[string]any{
		"missing":  nil,
		"extra":    {{"name": "bot", "image_ref": "img:1"}, {"name": "other", "image_ref": "img:1"}},
		"mismatch": {{"name": "other", "image_ref": "img:1"}},
	} {
		t.Run(label, func(t *testing.T) {
			meta.Tables["agents"] = rows
			reject(t, archiveWith(t, meta, nil))
		})
	}
	for _, value := range []string{"-1", "1.5", "1e2", "9223372036854775808", `"1"`, "null", "true"} {
		t.Run(value, func(t *testing.T) {
			meta.Tables["agents"] = []map[string]any{{"name": "bot", "image_ref": "img:1", "goal_config_revision": json.RawMessage(value)}}
			reject(t, archiveWith(t, meta, nil))
		})
	}
	t.Run("trailing JSON", func(t *testing.T) {
		meta, _ := builtMeta(t, s, dir)
		reject(t, archiveWith(t, meta, []tarEntry{{name: "meta.json", typ: tar.TypeReg, data: []byte("{} {}")}}))
	})
}

func TestRestoreMarkerCleanup(t *testing.T) {
	t.Parallel()
	s, dir := seed(t)
	meta, _ := builtMeta(t, s, dir)
	meta.Modules = map[string]json.RawMessage{"goal": json.RawMessage(`{}`)}
	data := archiveWith(t, meta, nil)
	refs := store.NewAgentReferences(s)
	mods := &fakeModules{available: map[string]bool{"goal": true}}
	opts := RestoreOptions{References: refs, Force: true, Modules: mods}
	original := readLocalIdentity(t, s, "bot")
	committed := 0
	opts.BeginRestore = func(context.Context, string) (RestoreGuard, error) {
		return RestoreGuard{Committed: func() {
			committed++
			got := readLocalIdentity(t, s, "bot")
			if revision := refs.RestoreRevision("bot", got.id); got == original || revision == nil || *revision != 0 {
				t.Error("new lifetime was not marked when the runtime retired")
			}
		}}, nil
	}
	// The deferred constraint fails after the marker has been bound.
	if _, err := s.DB.Exec(`CREATE TABLE fail_commit(name TEXT REFERENCES agents(name) DEFERRABLE INITIALLY DEFERRED);
		CREATE TRIGGER inject AFTER INSERT ON agents BEGIN INSERT INTO fail_commit VALUES ('absent'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(bytes.NewReader(data), s, dir, opts); err == nil || committed != 0 || refs.Removing("bot") || readLocalIdentity(t, s, "bot") != original {
		t.Fatalf("rollback failed: %v", err)
	}
	if _, err := s.DB.Exec("DROP TRIGGER inject"); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "regular-file")
	mustWrite(t, bad)
	if _, err := Restore(bytes.NewReader(data), s, bad, opts); err == nil || committed != 1 || refs.Removing("bot") {
		t.Fatalf("unpack failure: %v", err)
	}
	if len(mods.imports) != 0 {
		t.Fatal("failed restore dispatched an import")
	}
}
