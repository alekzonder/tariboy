package api

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
)

func TestThreadCommands(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, err := New(r, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, in, out any) {
		t.Helper()
		if err := a.Registry.Call(t.Context(), "core."+method, in, out); err != nil {
			t.Fatal(method, err)
		}
	}
	cwd := t.TempDir()
	var thread core.Thread
	call("thread.create", map[string]string{"harness": "codex", "permission_mode": "default", "cwd": cwd, "title": "demo"}, &thread)
	var updated core.Thread
	call("thread.update", map[string]string{"id": thread.ID, "model": "test"}, &updated)
	if updated.CWD != cwd || updated.Title != "demo" || updated.Model != "test" {
		t.Fatal(updated)
	}
	var rows []core.Thread
	call("thread.list", core.ThreadFilter{CWD: cwd}, &rows)
	if len(rows) != 1 || rows[0].ID != thread.ID {
		t.Fatal(rows)
	}
	var got core.Thread
	call("thread.get", core.ThreadID{ID: thread.ID}, &got)
	if got.Model != "test" || got.Title != "demo" {
		t.Fatal(got)
	}
	call("thread.remove", map[string]string{"id": thread.ID}, nil)
}

func TestThreadGrants(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "program"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"core.thread.get", "core.thread.list", "core.thread.history", "core.thread.watch", "core.thread.send", "core.thread.cancel", "core.thread.create", "core.thread.update", "core.thread.unload", "core.thread.remove", "core.thread.respond", "core.iteration.respond", "core.transcript", "core.iteration.send-keys", "core.iteration.screen", "core.harness.inspect"} {
		manifest := fmt.Sprintf(`{"name":"sample","protocol":1,"version":"1","binary":"program","permissions":{"methods":[%q]}}`, method)
		if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := r.Modules.Preview(t.Context(), dir)
		if (err != nil) != (method == "core.thread.respond" || method == "core.iteration.respond" || method == "core.transcript" || method == "core.iteration.send-keys" || method == "core.iteration.screen" || method == "core.harness.inspect") {
			t.Errorf("grant %s: %v", method, err)
		}
	}
}

func TestThreadObservationCannotResume(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range a.Commands {
		if cmd.Method == "core.thread.history" {
			if _, err := cmd.Definition.ValidateParams([]byte(`{"id":"id","run_id":"old"}`)); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("missing history")
}

func TestSessionReadsAreWatchableCommands(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"core.agent.activity", "core.iteration.output", "core.thread.list"} {
		found := false
		for _, cmd := range a.Commands {
			if cmd.Method == name && len(cmd.Watch) > 0 && cmd.Definition != nil {
				found = true
			}
		}
		if !found {
			t.Error(name)
		}
	}
}

func TestPermissionDiagnostics(t *testing.T) {
	bin, _ := filepath.Abs("../../core/internal/testdata")
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{"PATH=" + bin + ":/bin:/usr/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, err := New(r, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		request map[string]any
		want    []string
	}{
		{map[string]any{"harness": "opencode"}, []string{"ask", "opencode", "session", "default"}},
		{map[string]any{"harness": "codex", "permission_mode": "ask", "harness_options": map[string]string{"sandbox": "read-only"}}, []string{"ask", "codex", "session", "sandbox", "default"}},
		{map[string]any{"harness": "codex", "permission_mode": "secret-token\nprivate"}, []string{"permission_mode", "codex", "session", "default"}},
	} {
		tc.request["cwd"] = t.TempDir()
		err := a.Registry.Call(t.Context(), "core.thread.create", tc.request, nil)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("expected sanitized diagnostic, got %v", err)
		}
		for _, s := range tc.want {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("missing %q in %v", s, err)
			}
		}
	}
}
