package api

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	var page core.ThreadPage
	call("thread.page", map[string]any{"limit": 1, "query": "demo"}, &page)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != thread.ID || len(page.Projects) != 1 || page.Projects[0] != cwd {
		t.Fatal(page)
	}
	call("thread.pending", struct{}{}, &rows)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	var got core.Thread
	call("thread.get", core.ThreadID{ID: thread.ID}, &got)
	if got.Model != "test" || got.Title != "demo" {
		t.Fatal(got)
	}
	id := core.ThreadID{ID: thread.ID}
	call("thread.archive", id, nil)
	call("thread.list", core.ThreadFilter{}, &rows)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	call("thread.page", map[string]string{"scope": "archived", "query": "EMO"}, &page)
	if page.Total != 1 || page.Items[0].ArchivedAt == "" || !page.Items[0].UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatal(page)
	}
	call("thread.archive", id, nil)
	call("thread.list", map[string]string{"scope": "all", "query": "demo"}, &rows)
	if len(rows) != 1 || rows[0].ArchivedAt != page.Items[0].ArchivedAt {
		t.Fatal(rows)
	}
	call("thread.list", map[string]string{"scope": "archived", "query": cwd}, &rows)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	call("thread.restore", id, nil)
	call("thread.restore", id, nil)
	call("thread.list", core.ThreadFilter{}, &rows)
	if len(rows) != 1 || rows[0].ArchivedAt != "" || !rows[0].UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatal(rows)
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
	for _, method := range []string{"core.thread.get", "core.thread.list", "core.thread.history", "core.thread.history-page", "core.thread.watch", "core.thread.send", "core.thread.cancel", "core.thread.create", "core.thread.update", "core.thread.unload", "core.thread.remove", "core.thread.respond", "core.iteration.respond", "core.transcript", "core.iteration.send-keys", "core.iteration.screen", "core.harness.inspect"} {
		manifest := fmt.Sprintf(`{"name":"sample","protocol":1,"version":"1","binary":"program","permissions":{"methods":[%q]}}`, method)
		if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := r.Modules.Preview(t.Context(), dir)
		if (err != nil) != (method == "core.thread.history-page" || method == "core.thread.respond" || method == "core.iteration.respond" || method == "core.transcript" || method == "core.iteration.send-keys" || method == "core.iteration.screen" || method == "core.harness.inspect") {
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
	for _, name := range []string{"core.agent.activity", "core.iteration.output", "core.thread.list", "core.thread.page", "core.thread.get", "core.thread.pending"} {
		found := false
		for _, cmd := range a.Commands {
			if cmd.Method == name && len(cmd.Watch) > 0 && cmd.Definition != nil {
				if name == "core.agent.activity" && !slices.Contains(cmd.Watch, "thread.changed") {
					t.Error("activity revision will miss changes to older thread pages")
				}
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

func TestThreadProcessCommands(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	a, err := New(r, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method string, in, out any) error {
		return a.Registry.Call(t.Context(), "core.thread."+method, in, out)
	}
	cwd := t.TempDir()
	var th core.Thread
	if err := call("create", map[string]string{"harness": "stub", "permission_mode": "default", "cwd": cwd, "execution_mode": "exec"}, &th); err != nil || th.ExecutionMode != "exec" {
		t.Fatal(th, err)
	}
	var rows []core.Thread
	if err := call("list", map[string]string{"cwd": cwd, "agent": "bob"}, &rows); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	id := th.ID
	if err := call("send", map[string]string{"id": id, "text": "late", "run_id": "old"}, nil); err == nil {
		t.Fatal("stale send accepted")
	}
	if err := call("get", map[string]string{"id": id}, &th); err != nil || th.Status != "new" {
		t.Fatal(th, err)
	}
}

func TestThreadOperatorCommands(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for method, args := range map[string]string{
		"core.thread.list":      "--agent bob --before thread_a",
		"core.thread.start":     "id --prompt run",
		"core.thread.fork":      "id --prompt continue",
		"core.thread.send":      "id text --run-id run --request-id turn",
		"core.thread.logs":      "id stdout",
		"core.thread.output":    "id",
		"core.thread.screen":    "id --run-id run",
		"core.thread.resize":    "id 80 20 --run-id run",
		"core.thread.send-keys": `id --run-id run --items [{"key":"Enter"}]`,
		"core.iteration.start":  "bob --expected-thread-id id",
	} {
		found := false
		for _, cmd := range a.Commands {
			if cmd.Method != method {
				continue
			}
			found = true
			if _, err := cmd.Definition.Parse(strings.Fields(args)); err != nil {
				t.Error(method, err)
			}
		}
		if !found {
			t.Error("missing", method)
		}
	}
}

func TestThreadListWatchesLiveAgentState(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range a.Commands {
		if cmd.Method == "core.thread.list" {
			for _, event := range []string{"iteration.output", "core.agent.removed"} {
				if !slices.ContainsFunc(cmd.Watch, func(prefix string) bool { return strings.HasPrefix(event, prefix) }) {
					t.Error("missing refresh for", event)
				}
			}
			return
		}
	}
	t.Fatal("late approvals and turn IDs would not refresh before agent completion")
}

func TestAgentUploadsRequireVerifiedOperator(t *testing.T) {
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for method, params := range map[string]map[string]string{
		"core.iteration.start": {"name": "alice", "prompt": "test", "attachment_batch_id": "invalid"},
		"core.thread.fork":     {"id": "thread_1", "prompt": "test", "attachment_batch_id": "invalid"},
	} {
		if err := a.Registry.Call(t.Context(), method, params, nil); err == nil || !strings.Contains(err.Error(), "access denied") {
			t.Errorf("%s: %v", method, err)
		}
	}
}
