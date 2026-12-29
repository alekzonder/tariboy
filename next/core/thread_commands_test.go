package core

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/agent"
	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestThreadCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := filepath.Abs("internal/testdata")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "cmd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	base := t.TempDir()
	r := openLoop(t, Options{BaseDir: base, RuntimeDir: dir, ShimBin: bin, MailBin: "true", Environment: []string{
		"HOME=" + dir, "GOCOVERDIR=" + cmp.Or(os.Getenv("GOCOVERDIR"), dir), "PATH=" + fixtures + ":/bin:/usr/bin",
		"TARIBOY_BASE_DIR=" + base, "TARIBOY_RUNTIME_DIR=" + dir,
	}})
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	session := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample"}}
	r.Services.host = &testModules{session: session}
	reg := r.moduleRegistry(session)
	call := func(method string, in, out any) {
		t.Helper()
		name := "core.thread." + method
		session.Manifest.Permissions.Methods = nil
		if e, ok := errors.AsType[*rpckit.Error](reg.Call(ctx, name, in, nil)); !ok || e.Code != -32003 {
			t.Fatal("missing grant accepted", method, e)
		}
		session.Manifest.Permissions.Methods = []string{name}
		if err := reg.Call(ctx, name, in, out); err != nil {
			t.Fatal(method, err)
		}
	}
	var id ThreadID
	call("create", ThreadConfig{Title: "work", CWD: t.TempDir(), Harness: "codex", PermissionMode: "default"}, &id)
	if id.ID == "" {
		t.Fatal("missing ID")
	}
	cwd := t.TempDir()
	call("update", ThreadPatch{ID: id.ID, Model: new("demo"), Effort: new("high"), CWD: &cwd, HarnessOptions: map[string]any{"sandbox": "read-only"}}, nil)
	call("update", ThreadPatch{ID: id.ID, Title: new("updated")}, nil)
	th, err := r.Threads.Get(ctx, id.ID)
	if err != nil || th.Model != "demo" || th.Effort != "high" || th.Title != "updated" || th.CWD != cwd || th.PermissionMode != "default" || th.HarnessOptions["sandbox"] != "read-only" {
		t.Fatal(th, err)
	}
	var public map[string]any
	call("get", id, &public)
	if len(public) != 5 || public["title"] != "updated" || public["id"] != id.ID {
		t.Fatal(public)
	}
	var list []publicThread
	call("list", ThreadFilter{CWD: cwd}, &list)
	if len(list) != 1 || list[0].ID != id.ID {
		t.Fatal(list)
	}
	call("update", ThreadPatch{ID: id.ID, Harness: new("opencode"), Model: new(""), Effort: new(""), PermissionMode: new("default"), HarnessOptions: map[string]any{}}, nil)
	defer r.Threads.Remove(t.Context(), id.ID)
	var ack map[string]string
	session.Manifest.Permissions.Methods = []string{"core.thread.send"}
	if err := reg.Call(ctx, "core.thread.send", ThreadSend{ID: id.ID, Text: "never", Environment: &EnvironmentChange{}}, nil); err == nil {
		t.Fatal("module configured resources")
	}
	call("send", ThreadSend{ID: id.ID, Text: "prompt"}, &ack)
	if ack == nil || len(ack) != 0 {
		t.Fatal("legacy send must return {}", ack)
	}
	wait := func(status string) {
		t.Helper()
		for ctx.Err() == nil {
			got, err := r.Threads.Get(ctx, id.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status == status {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("waiting for", status, ctx.Err())
	}
	wait("permission")
	var batch ThreadBatch
	call("watch", ThreadCursor{ID: id.ID}, &batch)
	if batch.RunID == "" || len(batch.Events) == 0 {
		t.Fatal(batch)
	}
	call("cancel", id, nil)
	wait("ready")
	call("unload", id, nil)
	var events []harnesskit.Event
	call("history", id, &events)
	if len(events) != 1 || events[0].Text != "history" {
		t.Fatal(events)
	}
	call("remove", id, nil)
	if _, err := r.Threads.Get(ctx, id.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestThreadPermissionPolicy(t *testing.T) {
	bin, _ := filepath.Abs("internal/testdata")
	r := openLoop(t, Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{"PATH=" + bin + ":/bin:/usr/bin"}})
	c := ThreadConfig{Harness: "opencode", CWD: t.TempDir()}
	if _, err := r.Threads.Create(t.Context(), c); err == nil {
		t.Fatal("unavailable default accepted")
	}
	c.Harness = "codex"
	th, err := r.Threads.Create(t.Context(), c)
	if err != nil || th.PermissionMode != "ask" {
		t.Fatal(th, err)
	}
	if _, err = r.Threads.Patch(t.Context(), ThreadPatch{ID: th.ID, Harness: new("opencode")}); err == nil {
		t.Fatal("incompatible change accepted")
	}
	th, err = r.Threads.Patch(t.Context(), ThreadPatch{ID: th.ID, Title: new("test")})
	if err != nil || th.Harness != "codex" || th.PermissionMode != "ask" {
		t.Fatal(th, err)
	}
}

func TestPermissionUpgrade(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	mailAgent(t, r, []string{"mail"})
	a, err := r.Agents.Get(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	a.Harness, a.PermissionMode, a.ExecutionMode = "opencode", "", "session"
	if err = r.store.Update(ctx, func(tx *sql.Tx) error { return agent.Save(ctx, tx, a) }); err != nil {
		t.Fatal(err)
	}
	a, err = r.Agents.Patch(ctx, AgentPatch{Name: a.Name, Capabilities: &[]string{}})
	if err != nil || len(a.Capabilities) != 0 || a.PermissionMode != "" {
		t.Errorf("revoking grants changed policy: %+v %v", a, err)
	}
	th, err := r.Threads.Create(ctx, ThreadConfig{CWD: t.TempDir(), Harness: "codex", PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	th.PermissionMode, th.SessionID, th.RunID, th.Status = "", "native", "legacy", "ready"
	if err := os.MkdirAll(r.Threads.dir(th), 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(r.Threads.dir(th), "shim.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	if err = r.Threads.save(ctx, &th); err != nil {
		t.Fatal(err)
	}
	th, err = r.Threads.Patch(ctx, ThreadPatch{ID: th.ID, Title: new("renamed")})
	if err != nil || th.PermissionMode != "" || th.Title != "renamed" || th.RunID != "legacy" {
		t.Errorf("renaming changed policy: %+v %v", th, err)
	}
}

func TestPermissionLaunchVersion(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	dir := r.opts.RuntimeDir
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\ntest \"$1\" = --version || exit 1\necho 'codex-cli 99.0.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := mailAgent(t, r, nil)
	cfg.Harness, cfg.Name, cfg.PermissionMode = "codex", "alice", ""
	if a, err := r.Agents.Create(ctx, cfg); err != nil || a.PermissionMode != "auto-review" {
		t.Error("agent default", a.PermissionMode, err)
	}
	if a, err := r.Agents.Patch(ctx, AgentPatch{Name: "bob", Harness: new("codex"), PermissionMode: new("deny")}); err != nil || a.PermissionMode != "deny" {
		t.Error("agent patch", a.PermissionMode, err)
	}
	th, err := r.Threads.Create(ctx, ThreadConfig{Harness: "codex", CWD: dir})
	if err != nil || th.PermissionMode != "ask" {
		t.Fatal("thread default", th.PermissionMode, err)
	}
	th, err = r.Threads.Patch(ctx, ThreadPatch{ID: th.ID, PermissionMode: new("read-only")})
	if err != nil || th.PermissionMode != "read-only" {
		t.Error("thread patch", th.PermissionMode, err)
	}
}

func TestModuleCannotAccessAgentThread(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	owned := Thread{}
	owned.Agent = "bob"
	owned.ID = "private"
	if err := r.Threads.save(ctx, &owned); err != nil {
		t.Fatal(err)
	}
	session := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample"}}
	r.Services.host = &testModules{session: session}
	reg := r.moduleRegistry(session)
	session.Manifest.Permissions.Methods = []string{"core.thread.get", "core.thread.list", "core.thread.remove"}
	var list []publicThread
	if err := reg.Call(ctx, "core.thread.list", ThreadFilter{}, &list); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	for _, method := range []string{"get", "remove"} {
		if err := reg.Call(ctx, "core.thread."+method, ThreadID{owned.ID}, nil); err == nil {
			t.Fatal(method)
		}
	}
}

func TestThreadPageAndStaleInput(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	for _, id := range []string{"old", "new", "other"} {
		var item Thread
		item.ID, item.Agent, item.Title = id, "bob", strings.Repeat("x", 550000)
		if id == "other" {
			item.Agent = "alice"
		}
		if err := r.Threads.save(ctx, &item); err != nil {
			t.Fatal(err)
		}
	}
	for before, want := range map[string]string{"": "new", "new": "old", "missing": ""} {
		rows, err := r.Threads.Page(ctx, ThreadFilter{Agent: "bob", Before: before})
		if err != nil || want == "" && len(rows) != 0 || want != "" && (len(rows) != 1 || rows[0].ID != want) {
			t.Fatal(before, len(rows), err)
		}
	}
	var item Thread
	item.RunID, item.Reason = "run", "canceled"
	if err := r.Threads.sendAgent(ctx, &item, ThreadSend{RunID: "run", RequestID: "turn", Text: "late"}, "", ""); !errors.Is(err, harnesskit.ErrBusy) {
		t.Fatal(err)
	}
}

func TestThreadResourcesPinnedTree(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	skill, err := r.FixtureProvider().Save(ctx, ResourceDraft{SourceID: "my", Kind: "skill", Name: "review", Files: []ResourceFile{{Path: "SKILL.md", Content: "---\nname: review\ndescription: Check changes\n---\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := ThreadConfig{CWD: t.TempDir(), Harness: "stub", ExecutionMode: "exec", PermissionMode: "default"}
	th, err := r.Threads.CreateWithEnvironment(ctx, cfg, &EnvironmentChange{Add: []ResourceRef{skill.Ref}})
	if err != nil {
		t.Fatal(err)
	}
	other, err := r.Threads.Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	get := func(id string) (library.Tree, error) {
		env, err := readResources(ctx, r.store.DB, id, "")
		if err != nil {
			t.Fatal(err)
		}
		return env.exactTree(ctx, skill)
	}
	if _, err := get(other.ID); err == nil {
		t.Fatal("retrieved another thread's pin")
	}
	tree, err := get(th.ID)
	if err != nil || len(tree.Files) != 1 {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree.Dir, "SKILL.md"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := get(th.ID); err == nil {
		t.Fatal("accepted changed files")
	}
}

func TestThreadResourcesNoDraftSnapshot(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.opts.RuntimeDir, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	native := filepath.Join(cwd, ".agents", "skills", "native")
	if err := os.MkdirAll(native, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(native, "SKILL.md")
	if err := os.WriteFile(path, []byte("---\nname: native\ndescription: Original\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	th, err := r.Threads.Create(ctx, ThreadConfig{CWD: cwd, Harness: "codex", ExecutionMode: "exec", PermissionMode: "default"})
	if err != nil {
		t.Fatal(err)
	}
	started, err := r.Threads.Start(ctx, th.ID, "message")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	env, err := readResources(ctx, r.store.DB, th.ID, started.RunID)
	if err != nil || len(env.Native) != 1 || env.Native[0].Description != "Original" {
		t.Fatal("missing snapshot", env, err)
	}
}

func TestThreadResourcesUncommittedCleanup(t *testing.T) {
	ctx := t.Context()
	r := loopRuntime(t)
	skill, err := r.FixtureProvider().Save(ctx, ResourceDraft{SourceID: "my", Kind: "skill", Name: "review", Files: []ResourceFile{{Path: "SKILL.md", Content: "---\nname: review\ndescription: Changes\n---\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := ThreadConfig{CWD: t.TempDir(), Harness: "stub", ExecutionMode: "exec", PermissionMode: "default"}
	th, err := r.Threads.Create(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.DB.Exec("CREATE TRIGGER reject_resource BEFORE INSERT ON thread_resources BEGIN SELECT RAISE(FAIL,'refused'); END;"); err != nil {
		t.Fatal(err)
	}
	change := EnvironmentChange{Add: []ResourceRef{skill.Ref}}
	if _, err := r.Threads.CreateWithEnvironment(ctx, cfg, &change); err == nil {
		t.Fatal("create should fail")
	}
	if _, err := r.Threads.Configure(ctx, th.ID, change); err == nil {
		t.Fatal("configure should fail")
	}
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.SendRequest(ctx, ThreadSend{ID: th.ID, Text: "never", Environment: &change}); err == nil {
		t.Fatal("send should fail")
	}
	mailAgent(t, r, nil)
	if _, err := r.Iterations.StartWithEnvironment(ctx, "bob", "never", "", &change); err == nil {
		t.Fatal("reservation should fail")
	}
	for _, base := range []string{r.opts.BaseDir, r.agentDir("bob")} {
		dirs, err := filepath.Glob(filepath.Join(base, "thread-resources", "*", "*"))
		if err != nil || len(dirs) > 0 {
			t.Error("unowned resource revisions", dirs, err)
		}
	}
}

func TestModuleThreadEnvironmentGrants(t *testing.T) {
	ctx := t.Context()
	base := t.TempDir()
	r, err := Open(Options{BaseDir: base, RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	th, err := r.Threads.Create(ctx, ThreadConfig{Harness: "codex", PermissionMode: "default", CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	item, err := library.New(base, nil).Save(ctx, ResourceDraft{SourceID: "my", Kind: "skill", Name: "review", Files: []ResourceFile{{Path: "SKILL.md", Content: "---\nname: review\ndescription: Check changes\n---\nTest."}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.resolveAddition(ctx, th, item.Ref); err == nil {
		t.Fatal("unprepared local resource accepted")
	}
	root := filepath.Join(base, "modules", "sample", "data")
	if err = os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Join(base, "library", item.Ref.Path), filepath.Join(root, "review")); err != nil {
		t.Fatal(err)
	}
	session := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample"}}
	host := &testModules{session: session}
	r.Services.host = host
	reg := r.moduleRegistry(session)
	in := map[string]any{"ref": item.Ref, "directory": "review", "name": "review"}
	var got ResourceRef
	const method = "core.thread.prepare"
	if reg.Call(ctx, method, in, &got) == nil {
		t.Fatal("missing grant")
	}
	session.Manifest.Permissions.Methods = []string{method}
	if err := reg.Call(ctx, method, in, &got); err != nil || got.SourceID != "module:sample:my" {
		t.Fatal(got, err)
	}
	if reg.Call(ctx, "core.agent.prepare", in, nil) == nil {
		t.Fatal("agent grant implied")
	}
	agentThread := th
	agentThread.Agent = "example"
	if _, err := r.Threads.resolveAddition(ctx, agentThread, got); err == nil {
		t.Fatal("standalone grant crossed into agent thread")
	}
	if err := os.Symlink(filepath.Join(root, "review"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	in["directory"] = "alias"
	if reg.Call(ctx, method, in, nil) == nil {
		t.Fatal("symlink accepted")
	}
	in["directory"] = "../review"
	if reg.Call(ctx, method, in, nil) == nil {
		t.Fatal("unsafe path")
	}
	file := filepath.Join(root, "review", "SKILL.md")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, append(original, '!'), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.resolveAddition(ctx, th, got); err == nil {
		t.Fatal("edited selection accepted")
	}
	if err = os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	change := EnvironmentChange{Add: []ResourceRef{got}}
	session.Manifest.Permissions.Methods = nil
	if _, err := r.Threads.Configure(ctx, th.ID, change); err == nil {
		t.Fatal("revoked grant")
	}
	session.Manifest.Permissions.Methods = []string{method}
	if _, err := r.Threads.Configure(ctx, th.ID, change); err != nil {
		t.Fatal(err)
	}
	host.session = nil
	if _, err := r.Threads.planResources(ctx, r.store.DB, th, nil); err != nil {
		t.Fatal("existing connection requires provider", err)
	}
	if _, err := r.Threads.CreateWithEnvironment(ctx, th.Config, &change); err == nil {
		t.Fatal("provider stopped")
	}
	host.session = &module.Session{Context: ctx, Manifest: session.Manifest}
	if _, err := r.Threads.resolveAddition(ctx, th, got); err == nil {
		t.Fatal("preparation survived restart")
	}
	in["directory"] = "review"
	if err := r.moduleRegistry(host.session).Call(ctx, method, in, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Threads.resolveAddition(ctx, th, got); err != nil {
		t.Fatal(err)
	}

}
