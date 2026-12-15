package stores

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

const (
	Name = "stores"
	Exec = "tariboy-module-stores"
)

type buildCore interface {
	stores.LatestReader
	imageportable.Artifacts
	BuildAgentImage(context.Context, modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error)
	BuildAutoImage(context.Context, string) error
	StoreRemoved(context.Context, modproto.StoreRemovedRequest) error
}

// Module publishes a single catalog for one SDK process lifetime.
type Module struct {
	*modkit.Module
	pluginsDir string
	ready      chan struct{}
	started    atomic.Bool
	mu         sync.Mutex
	current    *state
}

type state struct {
	ctx context.Context
	*sourceServer
	calls   sync.WaitGroup
	core    buildCore
	archive http.Handler
	// Setup must not observe a removed Store until the core has been notified.
	// Take this gate before the catalog lock, never while holding it.
	setupGate chan struct{}
}

// New declares the commands, services and routes without touching the workdir.
func New(version, pluginsDir string) *Module {
	m := &Module{pluginsDir: pluginsDir, ready: make(chan struct{})}
	tool := modproto.AgentRoute{Method: http.MethodPost, Path: "/tools/image/build", Capability: "image-creator"}
	m.Module = &modkit.Module{
		Name: Name, Version: version,
		Manifest: func() modproto.Manifest {
			return modproto.Manifest{
				Exec: Exec, Description: "Store catalog, build sources and automatic builds",
				Permissions:  []string{modproto.PermImagesLatest, modproto.PermStoresCallbacks, modproto.PermImagesPortable},
				Capabilities: []string{tool.Capability},
				API: modproto.API{
					Groups:      []modproto.Group{{Path: "store", Summary: "Register and inspect image Stores"}},
					RawRoutes:   archiveRoutes(),
					AgentRoutes: []modproto.AgentRoute{tool},
				},
			}
		},
		Commands: m.commands(),
		Services: []modkit.Service{
			modkit.ServiceOf(storeproto.CatalogReadService, "List Store names and sources for onboarding", m.read),
			modkit.ServiceOf(storeproto.CatalogAddService, "Register a Store for onboarding", m.add),
		},
		Hooks: map[string]modkit.HookFunc{modproto.HookDataSnapshot: m.snapshot},
		Routes: func(mux *http.ServeMux) {
			registerSourceRoutes(m.source)(mux)
			registerArchiveRoutes(mux, m.archive)
			mux.HandleFunc(tool.Method+" "+tool.Path, m.buildImage)
		},
	}
	return m
}

// Ready closes once Start publishes the catalog.
func (m *Module) Ready() <-chan struct{} { return m.ready }

// Start runs under the SDK workdir lock. The scheduler runs inline so it
// cannot outlive the catalog, even while core calls back for a held source.
func (m *Module) Start(ctx context.Context, env modkit.Env) error {
	if !filepath.IsAbs(m.pluginsDir) {
		return errors.New("stores require an absolute plugins directory")
	}
	core, ok := env.Core.(buildCore)
	if !ok {
		return errors.New("stores require core image reads and Store callbacks")
	}
	if ctx.Err() != nil {
		return nil
	}
	if m.started.Swap(true) {
		return errors.New("stores already started")
	}
	db, err := catalogdb.OpenDB(env.Workdir)
	if err != nil {
		return err
	}
	catalog := stores.New(db, env.Workdir, core)
	if err := catalog.Sync(ctx); err != nil {
		db.Close()
		return err
	}
	s := &state{
		ctx: ctx, core: core, setupGate: make(chan struct{}, 1),
		archive:      newArchiveHandler(env.Workdir, core),
		sourceServer: &sourceServer{catalog: catalog, pluginsDir: m.pluginsDir},
	}
	m.mu.Lock()
	if ctx.Err() != nil {
		m.mu.Unlock()
		return db.Close()
	}
	m.current = s
	close(m.ready)
	m.mu.Unlock()

	catalog.RunAuto(ctx, core.BuildAutoImage, slog.Default())
	m.mu.Lock()
	m.current = nil
	m.mu.Unlock()
	s.calls.Wait()
	return db.Close()
}

var unavailable = modkit.Error{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "module stores is unavailable"}

// Admission and withdrawal share a lock. No handler holds it during a
// catalog wait, a socket call or an open source's lifetime.
func (m *Module) begin(parent context.Context) (*state, context.Context, func()) {
	m.mu.Lock()
	s := m.current
	if s == nil || s.ctx.Err() != nil {
		m.mu.Unlock()
		return nil, nil, nil
	}
	s.calls.Add(1)
	m.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	return s, ctx, func() {
		stop()
		cancel()
		s.calls.Done()
	}
}

func (s *state) lockSetup(ctx context.Context) error {
	select {
	case s.setupGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *state) unlockSetup() { <-s.setupGate }

func (m *Module) read(ctx context.Context, req storeproto.CatalogReadRequest) (storeproto.CatalogReadResult, error) {
	s, ctx, done := m.begin(ctx)
	if s == nil {
		return storeproto.CatalogReadResult{}, unavailable
	}
	defer done()
	if req.Setup {
		if err := s.lockSetup(ctx); err != nil {
			return storeproto.CatalogReadResult{}, sourceError(err)
		}
		defer s.unlockSetup()
	}
	return catalogRead(ctx, s.catalog, req)
}

func (m *Module) add(ctx context.Context, req storeproto.CatalogAddRequest) (storeproto.Registration, error) {
	s, ctx, done := m.begin(ctx)
	if s == nil {
		return storeproto.Registration{}, unavailable
	}
	defer done()
	return catalogAdd(ctx, s.catalog, req)
}

func (m *Module) snapshot(ctx context.Context, body json.RawMessage) (any, error) {
	dir, err := modkit.SnapshotDir(body)
	if err != nil {
		return nil, err
	}
	s, ctx, done := m.begin(ctx)
	if s == nil {
		return nil, unavailable
	}
	defer done()
	if err := s.catalog.Sync(ctx); err != nil {
		return nil, err
	}
	return modkit.SnapshotDB(ctx, s.catalog.DB, dir, catalogdb.DatabaseName)
}

func (m *Module) archive(w http.ResponseWriter, r *http.Request) {
	s, ctx, done := m.begin(r.Context())
	if s == nil {
		modkit.WriteError(w, unavailable)
		return
	}
	defer done()
	s.archive.ServeHTTP(w, r.WithContext(ctx))
}

func (m *Module) source(w http.ResponseWriter, r *http.Request) {
	s, ctx, done := m.begin(r.Context())
	if s == nil {
		modkit.WriteError(w, unavailable)
		return
	}
	defer done()
	s.handle(w, r.WithContext(ctx))
}
