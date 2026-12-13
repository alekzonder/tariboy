package plugins

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

func testTasksLaunch(t *testing.T) TasksLaunch {
	t.Helper()
	m := Manifest{Name: "tasks", Version: "1", ProtocolVersion: 2, Exec: "tariboy-module-tasks",
		Permissions: []string{modproto.PermAuditRedelivery, modproto.PermAgentsReferences}, Hooks: []string{modproto.HookIterationPrepare}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(t.TempDir(), m.Exec)
	if err := os.WriteFile(sibling, []byte("#!/bin/sh\necho '"+string(raw)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return TasksLaunch{Source: BundledModule{Manifest: m, Executable: sibling}}
}

func TestTasksStartupLaunchProvenance(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	m := launch.Source.Manifest
	if enabled, err := h.PrepareTasks(t.Context(), launch); err != nil || !enabled {
		t.Fatalf("prepare = %v %v", enabled, err)
	}
	if len(h.running) != 0 || h.cfg.Tokens.Count() != 0 {
		t.Fatal("supervision began during installation")
	}
	store := h.cfg.Store
	rec, found, err := store.Get("tasks")
	if err != nil || !found || rec.installationID == "" {
		t.Fatal("missing installation ID", err)
	}
	dir := h.versionDir(m.Name, m.Version)
	copy := rec
	copy.installationID = "other"
	if err := store.Upsert(copy); err != nil {
		t.Fatal(err)
	}
	if _, err := installCoreModule(h, dir); err == nil {
		t.Fatal("copied manifest granted bundled permissions")
	}
	_, manifest, id, err := h.launchManifest(rec, dir)
	if err != nil || len(manifest.OperatorDeadlines) == 0 {
		t.Fatal("no Tasks deadline rules", err)
	}
	cfg := h.supervisorConfig(&runningPlugin{ctx: t.Context(), rec: rec}, manifest, id, SpawnSpec{Name: m.Name}, dir, io.Discard)
	token, err := cfg.MintToken()
	if err != nil {
		t.Fatal(err)
	}
	live := resolveLiveToken(t, h.cfg.Tokens, token)
	if !live.CanAuditRedelivery() || !live.CanReferenceAgents() || !live.RequiresAgentIncarnation() {
		t.Fatal("missing verified privileges")
	}
	cfg.RevokeToken(token)
	select {
	case <-live.Lifetime():
	default:
		t.Fatal("lifetime not revoked")
	}
	if _, ok := h.cfg.Tokens.Resolve(token); ok {
		t.Fatal("revoked token still resolves")
	}
	for _, path := range []string{launch.Source.Executable, filepath.Join(dir, m.Exec), filepath.Join(dir, "plugin.json")} {
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.MintToken(); err == nil {
			t.Fatalf("missing %s accepted", path)
		}
		if err := os.Symlink(path+".old", path); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.MintToken(); err == nil {
			t.Fatalf("symlink %s accepted", path)
		}
		if err := os.Rename(path+".old", path); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetActiveVersion("tasks", "other"); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.MintToken(); err == nil || h.cfg.Tokens.Count() != 0 {
		t.Fatal("wrong active version accepted")
	}
}

func TestTasksStartupTombstoneWinsOverRecord(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	if enabled, err := h.PrepareTasks(t.Context(), launch); err != nil || !enabled {
		t.Fatal(err)
	}
	if err := h.cfg.Store.AddTombstone("tasks"); err != nil {
		t.Fatal(err)
	}
	h2 := NewHost(h.cfg)
	t.Cleanup(h2.StopAll)
	if enabled, err := h2.PrepareTasks(t.Context(), launch); err != nil || enabled {
		t.Fatal("tombstoned provider declared", err)
	}
	if _, ok := h2.HookProvider(modproto.HookIterationPrepare); ok {
		t.Fatal("tombstoned provider still required")
	}
	if err := h2.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if h2.running["tasks"] != nil {
		t.Fatal("tombstoned provider still supervised")
	}
}

func TestTasksStartupStalePoll(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	invoked := make(chan struct{})
	release := make(chan struct{})
	launch.Attempted = make(chan struct{})
	launch.CallService = func(ctx context.Context, module, name string, in, out any) error {
		if module != "tasks" || name != "startup.status" {
			t.Errorf("status: %s %s", module, name)
		}
		close(invoked)
		select {
		case <-ctx.Done():
		case <-release:
		}
		return json.Unmarshal([]byte(`{"ready":true,"attempted":true}`), out)
	}
	h.tasks = &launch
	m := launch.Source.Manifest
	id := Identity{Name: m.Name, Protocol: modproto.ProtocolV2}
	token, err := h.cfg.Tokens.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	rp := &runningPlugin{ctx: t.Context(), state: "running", token: token}
	h.running[m.Name] = rp
	defer delete(h.running, m.Name)
	h.serving[m.Name] = rp
	done := make(chan struct{})
	go func() { defer close(done); h.pollTasks(t.Context(), rp) }()
	select {
	case <-invoked:
	case <-time.After(5 * time.Second):
		t.Fatal("did not poll")
	}
	next, err := h.cfg.Tokens.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	rp.mu.Lock()
	rp.token = next
	rp.mu.Unlock()
	defer h.cfg.Tokens.Revoke(next)
	h.cfg.Tokens.Revoke(token)
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("old poll outlived its provider")
	}
	select {
	case <-launch.Attempted:
		t.Fatal("accepted a stale attempt")
	default:
	}
}
