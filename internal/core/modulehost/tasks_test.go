package modulehost

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type TasksLaunch struct {
	Source     BundledModule
	CoreSocket string
	bundled.TaskConfig
}

func (l TasksLaunch) prepare(t *testing.T, h *Host) (bool, error) {
	t.Helper()
	return h.prepareProvider(t.Context(), l.Source, l.CoreSocket, bundled.Tasks(l.TaskConfig))
}

func testTasksLaunch(t *testing.T) TasksLaunch {
	t.Helper()
	m := Manifest{Name: "tasks", Version: "1", ProtocolVersion: 2, Exec: "tariboy-module-tasks",
		Permissions: []string{modproto.PermAuditRedelivery, modproto.PermAgentsReferences}, Hooks: []string{modproto.HookIterationPrepare}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(t.TempDir(), m.Exec)
	if err := testutil.WriteExecutable(sibling, []byte("#!/bin/sh\necho '"+string(raw)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return TasksLaunch{Source: BundledModule{Manifest: m, Executable: sibling}}
}

func TestTasksStartupLaunchProvenance(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	m := launch.Source.Manifest
	if enabled, err := launch.prepare(t, h); err != nil || !enabled {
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
	if err != nil || len(manifest.State.OperatorDeadlines) == 0 {
		t.Fatal("no Tasks deadline rules", err)
	}
	cfg := h.supervisorConfig(&runningModule{ctx: t.Context(), rec: rec}, manifest, id, SpawnSpec{Name: m.Name}, dir, io.Discard)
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
	for _, path := range []string{launch.Source.Executable, filepath.Join(dir, m.Exec), filepath.Join(dir, "module.json")} {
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
	if enabled, err := launch.prepare(t, h); err != nil || !enabled {
		t.Fatal(err)
	}
	if err := h.cfg.Store.AddTombstone("tasks"); err != nil {
		t.Fatal(err)
	}
	h2 := NewHost(h.cfg)
	t.Cleanup(h2.StopAll)
	if enabled, err := launch.prepare(t, h2); err != nil || enabled {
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
	h.supervised["tasks"] = &supervisedModule{source: launch.Source, provider: bundled.Tasks(launch.TaskConfig)}
	m := launch.Source.Manifest
	id := Identity{Name: m.Name, Protocol: modproto.ProtocolV2}
	token, err := h.cfg.Tokens.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	rp := &runningModule{ctx: t.Context(), state: "running", token: token}
	h.running[m.Name] = rp
	defer delete(h.running, m.Name)
	h.serving[m.Name] = rp
	done := make(chan struct{})
	go func() { defer close(done); h.pollStartup(t.Context(), m.Name, rp, h.servingLifetime(m.Name)) }()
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

type heldDelivery struct {
	reached, release chan struct{}
}

func (d heldDelivery) Undelivered(string, int) ([]mail.Letter, error) {
	close(d.reached)
	<-d.release
	return nil, nil
}
func (heldDelivery) MarkDelivered(string, int64) error { return nil }

func TestProviderStartupAddressDelivery(t *testing.T) {
	t.Parallel()
	d := heldDelivery{make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(d.release) })
	defer release()
	h := moduleHost(t, func(cfg *HostConfig) { cfg.AddressMail = d })
	m := Manifest{Name: "example", ProtocolVersion: modproto.ProtocolV2}
	m.Mail.AddressSchemes = []string{"queue"}
	provider := bundled.Provider{Name: m.Name, Attempted: make(chan struct{})}
	unblock := make(chan struct{})
	var calls atomic.Int32
	provider.Probe = func(ctx context.Context) (bool, bool, error) {
		if calls.Add(1) == 1 {
			return true, false, nil
		}
		select {
		case <-ctx.Done():
			return false, false, ctx.Err()
		case <-unblock:
			return true, true, nil
		}
	}
	h.supervised[m.Name] = &supervisedModule{source: BundledModule{Manifest: m}, provider: provider}
	token, err := h.cfg.Tokens.Mint(Identity{Name: m.Name, Protocol: modproto.ProtocolV2})
	if err != nil {
		t.Fatal(err)
	}
	defer h.cfg.Tokens.Revoke(token)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rp := &runningModule{ctx: ctx, state: "running", token: token, cancel: cancel}
	h.running[m.Name] = rp
	defer func() { h.mu.Lock(); delete(h.running, m.Name); h.mu.Unlock() }()
	activation := h.supervisedActivation(rp, m, "")
	if err := activation(true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-provider.Attempted:
	case <-time.After(5 * time.Second):
		t.Fatal("missing attempt")
	}
	select {
	case <-d.reached:
		t.Fatal("delivery before ready")
	default:
	}
	close(unblock)
	select {
	case <-d.reached:
	case <-time.After(3 * time.Second):
		t.Fatal("missing delivery")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- activation(false) }()
	select {
	case <-stopped:
		t.Fatal("released socket during delivery")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("did not join delivery")
	}
	h.addressMu.Lock()
	defer h.addressMu.Unlock()
	if len(h.addressWakes) != 0 {
		t.Fatal("stale delivery goroutine")
	}
}

func TestTasksStartupDoesNotReplaceDrainingLife(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(cfg *HostConfig) { cfg.DrainAfter = func(time.Duration) <-chan time.Time { return time.After(0) } })
	launch := testTasksLaunch(t)
	if enabled, err := launch.prepare(t, h); err != nil || !enabled {
		t.Fatal(err)
	}
	prev := &runningModule{done: make(chan struct{})}
	defer close(prev.done)
	h.draining["tasks"] = prev
	rec, _, err := h.cfg.Store.Get("tasks")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(rec); err == nil {
		t.Fatal("reused a draining socket")
	}
	if h.draining["tasks"] != prev {
		t.Fatal("forgot a draining Tasks life")
	}
}

func TestTasksStartupInterruptedMarker(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	prepare := func(h *Host) {
		t.Helper()
		if enabled, err := launch.prepare(t, h); err != nil || !enabled {
			t.Fatal(err)
		}
	}
	// Stop the first install immediately after the version directory rename.
	// Reopening must be able to verify the published files without chmod.
	src := launch.Source
	m := src.Manifest
	staging, err := h.stageBundled(src.Executable, m)
	if err != nil {
		t.Fatal(err)
	}
	record := Record{Name: m.Name, Version: m.Version, ProtocolVersion: m.ProtocolVersion, Exec: m.Exec,
		SourcePath: filepath.Dir(src.Executable), Enabled: true, Bundled: true, installationID: "fresh"}
	if err := h.cfg.Store.createSupervised(record); err != nil {
		t.Fatal(err)
	}
	if err := placeVersion(staging, h.versionDir(m.Name, m.Version), m); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(h.dir("tasks"), activeVersionFile)
	reopen := func() *Host {
		next := NewHost(h.cfg)
		t.Cleanup(next.StopAll)
		prepare(next)
		return next
	}
	if err := h.cfg.Store.SetActiveVersion("tasks", "different"); err != nil {
		t.Fatal(err)
	}
	reopen()
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatal("repaired over conflicting active version")
	}
	if err := h.cfg.Store.SetActiveVersion("tasks", record.Version); err != nil {
		t.Fatal(err)
	}
	if err := reopen().verifySupervisedLaunch(t.Context(), record); err != nil {
		t.Fatal("interrupted publication did not recover", err)
	}
	if err := os.WriteFile(marker, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := reopen().verifySupervisedLaunch(t.Context(), record); err == nil {
		t.Fatal("replaced a conflicting marker")
	}
}

func TestTasksStartupVerifiesAgentProgram(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	launch := testTasksLaunch(t)
	src := &launch.Source
	src.Manifest.AgentBins = []modproto.AgentBin{{Name: "ttasks", Exec: "tariboy-tasks"}}
	raw, err := json.Marshal(src.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := testutil.WriteExecutable(src.Executable, []byte("#!/bin/sh\necho '"+string(raw)+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(filepath.Dir(src.Executable), "tariboy-tasks")
	if err := testutil.WriteExecutable(sibling, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if enabled, err := launch.prepare(t, h); err != nil || !enabled {
		t.Fatalf("prepare = %v %v", enabled, err)
	}
	rec, _, err := h.cfg.Store.Get("tasks")
	if err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(h.versionDir("tasks", rec.Version), "tariboy-tasks")
	if got := h.AgentPrograms()["ttasks"]; got != installed {
		t.Fatalf("handoff program %q", got)
	}
	for _, path := range []string{installed, sibling} {
		if err := os.Rename(path, path+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".saved", path); err != nil {
			t.Fatal(err)
		}
		if err := h.verifySupervisedLaunch(t.Context(), rec); err == nil {
			t.Errorf("accepted a symlink as the client at %s", path)
		}
		if got := h.AgentPrograms()["ttasks"]; got != "" {
			t.Errorf("kept unverified client at %s", got)
		}
		if err := os.Rename(path+".saved", path); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.verifySupervisedLaunch(t.Context(), rec); err == nil {
			t.Errorf("accepted non-executable client %s", path)
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
}
