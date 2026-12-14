package tasksmodule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	agentgroups "github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

const privateModule = "tasks-private-test"

type privateFixture struct {
	t          *testing.T
	core       *store.Store
	dir        string
	db         *database
	unlock     func()
	verifyPair func(context.Context) error
	tokens     *plugins.TokenRegistry
	host       *plugins.Host
	env        plugins.EmbeddedEnv
	refs       *store.AgentReferences
	project    func([]modproto.AgentView) ([]modproto.AgentView, error)
}

// Sequential tests only. Each isolates its environment and owns both stores.
func newPrivateFixture(t *testing.T) *privateFixture {
	t.Helper()
	return newPrivateFixtureAt(t, storetest.Open(t), privateDatabaseDir(t))
}

func newPrivateFixtureAt(t *testing.T, core *store.Store, dir string) *privateFixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	t.Setenv("TARIBOY_RUNTIME_DIR", t.TempDir())
	t.Setenv("TARIBOY_HTTP_ADDR", "127.0.0.1:0")
	h := &privateFixture{t: t, core: core, dir: dir, tokens: plugins.NewTokenRegistry(nil), refs: store.NewAgentReferences(core)}
	h.host = plugins.NewHost(plugins.HostConfig{Tokens: h.tokens, Store: plugins.NewStore(core, nil), PluginsDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t)})
	t.Cleanup(h.host.StopAll)
	env, err := h.host.AddEmbedded(plugins.Manifest{
		Name: privateModule, ProtocolVersion: 2, Version: "1",
		Permissions: []string{modproto.PermAgentsRead, modproto.PermAgentsReferences, modproto.PermEventsRead},
		Events:      []string{modproto.EventAgentChanged, modproto.EventIterationFinished, modproto.EventAgentConfigChanged, modproto.EventAgentCreated, modproto.EventAgentRemoved},
		Hooks:       []string{modproto.HookAgentRemoveCheck},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.env = env
	t.Cleanup(func() { h.host.StopEmbedded(privateModule) })
	h.open()
	// Keep the installation identity independent of either database.
	file := h.db.file
	h.verifyPair = func(ctx context.Context) error {
		if h.core != core || !os.SameFile(file, h.db.file) {
			return errors.New("wrong installation pair")
		}
		return ctx.Err()
	}
	return h
}

func (h *privateFixture) open() {
	h.unlock = holdPrivateLock(h.t, h.dir)
	h.db = openTestDatabase(h.t, h.dir)
}

func (h *privateFixture) stop() {
	if err := h.db.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.unlock()
}

func (h *privateFixture) reopen() {
	h.stop()
	h.open()
}

// Serve takes the SDK workdir lock before OnListening. Use an independent
// context so test cleanup closes the database before releasing the lock.
func holdPrivateLock(t *testing.T, dir string) func() {
	t.Helper()
	return holdPrivateLockAt(t, dir, filepath.Join(testutil.ShortDir(t), "lock.sock"))
}

func holdPrivateLockAt(t *testing.T, dir, socket string) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	listening, done := make(chan struct{}), make(chan error, 1)
	cfg := modkit.ServeConfig{Workdir: dir, Socket: socket, OnListening: func() { close(listening) }}
	go func() { done <- modkit.Serve(ctx, &modkit.Module{Name: privateModule}, nil, cfg) }()
	select {
	case <-listening:
	case err := <-done:
		cancel()
		t.Fatalf("acquire SDK lock: %v", err)
	}
	unlock := sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(unlock)
	return unlock
}

type privateFixtureAgents struct {
	moduleapi.AgentReader
	h *privateFixture
}

func (a privateFixtureAgents) ListAgents() ([]modproto.AgentView, error) {
	agents, err := a.AgentReader.ListAgents()
	if err != nil || a.h.project == nil {
		return agents, err
	}
	return a.h.project(agents)
}

func (h *privateFixture) apiConfig() moduleapi.Config {
	return moduleapi.Config{
		Tokens: h.tokens, References: h.refs, Events: modevents.New(h.core),
		RestoreRevision: h.refs.RestoreRevision,
		Agents:          privateFixtureAgents{moduleapi.NewStoreReader(agent.NewStore(h.core), agentgroups.NewStore(h.core, time.Now)), h},
	}
}

func (h *privateFixture) privateExec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.db.writer.Exec(query, args...); err != nil {
		h.t.Fatal(err)
	}
}
