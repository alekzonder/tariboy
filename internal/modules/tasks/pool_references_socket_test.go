package tasksmodule

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/agentdir"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/backup"
	"github.com/alekzonder/tariboy/internal/loop"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Simulate the switch only on this frozen test pair. Seed before import,
// then remove the legacy rows so their FK cannot mask missing protection.
func switchedPool(t *testing.T) *rehearsal {
	t.Helper()
	h := newRehearsal(t)
	h.populate()
	h.seed("INSERT INTO agents(name,image_ref) VALUES ('next','bare')")
	ref := modproto.AgentReference{Name: "worker", Incarnation: h.identity("worker")}
	if _, err := h.poolClient(nil).PatchAgentReferences(t.Context(), modproto.AgentReferencePatch{Version: "0", Hold: []modproto.AgentReference{ref}}); err != nil {
		t.Fatal(err)
	}
	h.transfer(4, "")
	h.verify()
	(&referenceTrace{h: h}).checkMembers("worker")
	h.seed("DELETE FROM task_agent_pool_members")
	return h
}

func (h *rehearsal) identity(name string) string {
	h.t.Helper()
	ag, err := agent.NewStore(h.core).Get(name)
	if err != nil {
		h.t.Fatal(err)
	}
	return ag.ModuleView().Incarnation
}

func servePoolSocket(t *testing.T, path string, handler http.Handler) {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

type poolRemoval struct {
	*rehearsal
	*referenceTrace
	svc      *tasks.Service
	dir, run string
}

func (p *poolRemoval) manager(host *plugins.Host) *loop.Manager {
	m := loop.NewManager(loop.ManagerConfig{Store: agent.NewStore(p.core), Log: slog.Default(), AgentsDir: p.dir, RuntimeDir: p.run,
		References: p.refs, RemoveCheck: host.CheckGuardedAgentRemoval})
	p.t.Cleanup(m.Shutdown)
	return m
}

func newPoolRemoval(t *testing.T) *poolRemoval {
	t.Helper()
	h := switchedPool(t)
	tr := &referenceTrace{h: h}
	p := &poolRemoval{h, tr, h.privateService(h.poolClient(tr.wrap)), t.TempDir(), testutil.ShortDir(t)}
	for _, name := range []string{"worker", "next"} {
		if err := os.Mkdir(filepath.Join(p.dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.socket(name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func (p *poolRemoval) socket(name string) string {
	return agentdir.New(p.dir, name).WithRuntime(p.run).Sock()
}

func (p *poolRemoval) intact(name, id string) {
	p.t.Helper()
	if _, err := os.Stat(p.socket(name)); err != nil || p.refs.Removing(name) || p.identity(name) != id {
		p.t.Fatalf("%s torn down, marked or replaced: %v", name, err)
	}
}

func (p *poolRemoval) serveHook(wrap func(http.Handler) http.Handler) {
	p.t.Helper()
	handler := New(Config{Version: "1", RemoveCheck: &RemovalChecker{Pools: p.svc}}).Handler()
	handler = wrap(handler)
	servePoolSocket(p.t, p.env.Socket, handler)
	if err := p.host.ServeEmbedded(rehearsalModule); err != nil {
		p.t.Fatal(err)
	}
}

func (p *poolRemoval) probeWriters() {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), time.Second)
	defer cancel()
	for _, db := range []*sql.DB{p.core.DB, p.db.writer} {
		if _, err := db.ExecContext(ctx, "CREATE TEMP TABLE writer_probe(id INTEGER)"); err != nil {
			p.t.Fatal(err)
		}
	}
}

func TestPoolReferenceSocketRace(t *testing.T) {
	// Sequential for the rehearsal's temporary grant.
	for _, mode := range []store.RemoveMode{store.RemoveModeRemove, store.RemoveModePurge} {
		for _, order := range []string{"marked", "reserved", "unbind"} {
			t.Run(string(mode)+"/"+order, func(t *testing.T) { racePoolRemoval(t, mode, order) })
		}
	}
	t.Run("late reply", testPoolLateReply)
	t.Run("replacement", testPoolReplacement)
	t.Run("inventory", testPoolInventory)
}

func racePoolRemoval(t *testing.T, mode store.RemoveMode, order string) {
	p := newPoolRemoval(t)
	name := "next"
	if order == "unbind" {
		name = "worker"
	}
	id := p.identity(name)
	hook := make(chan struct{})
	p.serveHook(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(hook)
			next.ServeHTTP(w, r)
		})
	})
	manager := p.manager(p.host)
	arrived, proceed := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(proceed) })
	defer resume()
	pause := func(patch modproto.AgentReferencePatch) {
		if order == "unbind" && len(patch.Release) > 0 || order != "unbind" && len(patch.Hold) > 0 {
			close(arrived)
			<-proceed
		}
	}
	p.mu.Lock()
	if order == "reserved" {
		p.afterPatch = pause
	} else {
		p.beforePatch = pause
	}
	p.mu.Unlock()
	edited, removed := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := p.svc.RebindAgentPool(t.Context(), tasks.CustomerActor("test"), "FIX", "devs", []string{"next"}, 3, "swap")
		edited <- err
	}()
	select {
	case <-arrived:
	case err := <-edited:
		t.Fatalf("edit missed barrier: %v", err)
	}
	if order == "reserved" {
		// With the reply in flight and no provider, only the core reference
		// protects the runtime. No private membership exists for next yet.
		checkSchemaRows(t, p.db.reader, "SELECT agent FROM task_agent_pool_members", "worker")
		absent := plugins.NewHost(plugins.HostConfig{Store: plugins.NewStore(p.core, nil), PluginsDir: t.TempDir()})
		t.Cleanup(absent.StopAll)
		if err := p.manager(absent).Remove(name, true, mode); err == nil || err.Error() != "agent next is referenced by module "+rehearsalModule {
			t.Fatalf("pending hold: %v", err)
		}
		p.intact(name, id)
	}
	go func() { removed <- manager.Remove(name, true, mode) }()
	select {
	case <-hook:
	case err := <-removed:
		t.Fatalf("hook not reached: %v", err)
	}
	p.probeWriters()
	if !p.refs.Removing(name) {
		t.Error("hook ran before removal marker")
	}
	resume()
	editErr, removeErr := <-edited, <-removed
	switch order {
	case "marked":
		requirePoolConflict(t, editErr, modproto.CodeAgentRemoving)
		p.checkEdits(1, "confirm", "+next")
		p.checkMembers("worker")
	case "reserved":
		if editErr != nil || removeErr == nil || removeErr.Error() != "agent next is a member of agent pool devs in queue FIX; remove it from the pool in the queue settings, then delete the agent" {
			t.Fatalf("edit=%v removal=%v", editErr, removeErr)
		}
		p.intact(name, id)
		p.checkEdits(1, "confirm", "+next", "-worker")
		p.checkMembers("next")
		return
	case "unbind":
		if editErr != nil {
			t.Fatal(editErr)
		}
		p.checkEdits(1, "confirm", "+next", "-worker")
		p.checkMembers("next")
	}
	if removeErr != nil || p.refs.Removing(name) {
		t.Fatalf("remove %s: %v", name, removeErr)
	}
	if _, err := agent.NewStore(p.core).Get(name); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("agent still present: %v", err)
	}
}

func requirePoolConflict(t *testing.T, err error, code string) {
	t.Helper()
	var ce *modkit.CoreError
	if !errors.As(err, &ce) || ce.Status != 409 || ce.Code != code {
		t.Fatalf("want 409 %s, got %v", code, err)
	}
}

func testPoolReplacement(t *testing.T) {
	p := newPoolRemoval(t)
	var archive bytes.Buffer
	if _, err := backup.Build(&archive, p.core, p.dir, "next", backup.Options{}, time.Now); err != nil {
		t.Fatal(err)
	}
	restore := func(name string) error {
		_, err := backup.Restore(bytes.NewReader(archive.Bytes()), p.core, p.dir, backup.RestoreOptions{NewName: name, Force: true, References: p.refs, Context: t.Context()})
		return err
	}
	id := p.identity("worker")
	if err := restore("worker"); err == nil {
		t.Fatal("overwrote a referenced worker")
	}
	p.intact("worker", id)
	checkSchemaRows(t, p.core.Reader(), "SELECT current_task_key FROM task_agent_goals WHERE agent='worker'", "FIX-abcd")
	old := p.identity("next")
	p.mu.Lock()
	p.beforePatch = func(modproto.AgentReferencePatch) {
		if err := restore("next"); err != nil {
			t.Error(err)
		}
	}
	p.mu.Unlock()
	_, err := p.svc.RebindAgentPool(t.Context(), tasks.CustomerActor("test"), "FIX", "devs", []string{"next"}, 3, "swap")
	requirePoolConflict(t, err, modproto.CodeAgentChanged)
	if p.identity("next") == old {
		t.Fatal("restore reused the previous identity")
	}
	p.checkEdits(1, "confirm", "+next")
	p.checkMembers("worker")
}

func testPoolInventory(t *testing.T) {
	p := newPoolRemoval(t)
	id := p.identity("worker")
	m := p.manager(p.host)
	// Restart the provider after it reads a real membership but before
	// the host receives the refusal. It reuses the same socket.
	var restart sync.Once
	p.serveHook(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			restart.Do(func() {
				p.host.StopEmbedded(rehearsalModule)
				if _, err := p.host.AddEmbedded(plugins.Manifest{Name: rehearsalModule, Version: "1", ProtocolVersion: 2, Hooks: []string{modproto.HookAgentRemoveCheck}}); err != nil {
					t.Error(err)
				}
				if err := p.host.ServeEmbedded(rehearsalModule); err != nil {
					t.Error(err)
				}
			})
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
		})
	})
	unavailable := func(want string) {
		t.Helper()
		var ue api.UserError
		if err := m.Remove("worker", true, store.RemoveModeRemove); !errors.As(err, &ue) || ue.Status != 503 || ue.Code != modproto.CodeModuleUnavailable || ue.Msg != want {
			t.Fatalf("want 503 %s, got %v", want, err)
		}
		p.intact("worker", id)
	}
	unavailable("module " + rehearsalModule + " is unavailable")
	records := plugins.NewStore(p.core, nil)
	rec := plugins.Record{Name: "missing", Version: "1", Enabled: true, ProtocolVersion: 2}
	if err := records.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	unavailable("module inventory is unavailable")
	p.checkEdits(1, "confirm")

	// A new host sees the same durable references with the owner absent
	// or installed but disabled. Neither state can authorize teardown.
	p.host.StopEmbedded(rehearsalModule)
	if err := records.Delete(rec.Name); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	host := plugins.NewHost(plugins.HostConfig{Store: records, PluginsDir: dir})
	t.Cleanup(host.StopAll)
	m = p.manager(host)
	refuse := func() {
		t.Helper()
		if err := m.Remove("worker", true, store.RemoveModePurge); err == nil || err.Error() != "agent worker is referenced by module "+rehearsalModule {
			t.Fatalf("durable refusal: %v", err)
		}
		p.intact("worker", id)
	}
	refuse()
	pkg := filepath.Join(dir, rehearsalModule, "1")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"tasks-handover-test","version":"1","protocol_version":2,"exec":"fixture","hooks":["agent.remove.check"]}`
	if err := os.WriteFile(filepath.Join(pkg, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	rec.Name, rec.Enabled = rehearsalModule, false
	if err := records.Upsert(rec); err != nil {
		t.Fatal(err)
	}
	if got := host.Modules(); len(got) != 1 || got[0].Name != rehearsalModule || got[0].Enabled || !got[0].Manifest.HasHook(modproto.HookAgentRemoveCheck) {
		t.Fatal("missing disabled provider")
	}
	refuse()
	p.checkMembers("worker")
}

// Hold the actual reply outside the trace lock. Cancel the SDK call after
// the core commits, then let a fresh edit finish before sending that reply.
func testPoolLateReply(t *testing.T) {
	h := switchedPool(t)
	tr := &referenceTrace{h: h}
	arrived, proceed, sent := make(chan struct{}), make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(proceed) })
	defer resume()
	var patches atomic.Int32
	client := h.poolClient(func(api http.Handler) http.Handler {
		handler := tr.wrap(api)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch || patches.Add(1) != 2 {
				handler.ServeHTTP(w, r)
				return
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			close(arrived)
			<-proceed
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			close(sent)
		})
	})
	svc := h.privateService(client)
	swap := func(ctx context.Context, name string, rev int64) error {
		_, err := svc.RebindAgentPool(ctx, tasks.CustomerActor("test"), "FIX", "devs", []string{name}, rev, "")
		return err
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- swap(ctx, "next", 3) }()
	select {
	case <-arrived:
	case err := <-done:
		t.Fatalf("no hold reply: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("lost hold: %v", err)
	}
	checkSchemaRows(t, h.db.reader, "SELECT agent FROM task_agent_pool_members", "worker")
	if err := swap(t.Context(), "next", 3); err != nil {
		t.Fatal(err)
	}
	tr.checkMembers("next")
	resume()
	<-sent
	if err := swap(t.Context(), "worker", 4); err != nil {
		t.Fatal(err)
	}
	tr.checkEdits(2, "confirm", "+next", "-next", "+next", "-worker", "+worker", "-next")
	tr.checkMembers("worker")
}
