package commands

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	storesmodule "github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/storefixture"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func storesManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	m, err := modulehost.StoresManifest(version.Version)
	if err != nil {
		t.Fatal(err)
	}
	m.State.OperatorDeadlines = bundled.StoresOperatorDeadlines()
	return m
}

// storesCore implements the two core calls made by these command tests.
type storesCore struct {
	*modkit.Client
	c      *dispatch.Ctx
	source string
}

func (s storesCore) LatestImages(ctx context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	return imageStore(s.c).LatestImages(ctx, req)
}

func (s storesCore) StoreRemoved(_ context.Context, req modproto.StoreRemovedRequest) error {
	return onboarding.MarkRemoved(s.c.Store, storeproto.Registration{Name: req.Name, Source: req.Source}, s.source)
}

type storeModule struct {
	*dispatch.Ctx
	host    *storefixture.Host
	workdir string
	reg     *dispatch.Registry
	server  *api.Server
}

// The command gateway and the private source socket share one running module.
// Compose tests also need Tasks served by the same operator gateway.
func startStores(t *testing.T, c *dispatch.Ctx, tasks *tasksmodule.Module, wrap func(http.Handler) http.Handler) *storeModule {
	t.Helper()
	return startStoresWithSource(t, c, tasks, wrap, onboarding.DefaultStoreSource)
}

func startStoresWithSource(t *testing.T, c *dispatch.Ctx, tasks *tasksmodule.Module, wrap func(http.Handler) http.Handler, source string) *storeModule {
	t.Helper()
	modulesDir := filepath.Join(c.BaseDir, "modules")
	dir := filepath.Join(modulesDir, "stores", "workdir")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	m := storesmodule.New(version.Version, modulesDir)
	done := make(chan error, 1)
	go func() { done <- m.Start(t.Context(), modkit.Env{Workdir: dir, Core: storesCore{c: c, source: source}}) }()
	select {
	case err := <-done:
		t.Fatalf("Stores stopped before readiness: %v", err)
	case <-m.Ready():
	}
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	h := m.Handler()
	if wrap != nil {
		h = wrap(h)
	}
	host := storefixture.Serve(t, h)
	c.StoreSources = storesource.New(host)
	reg := dispatch.New()
	if tasks != nil {
		reg = BuildRegistry()
	}
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) {
		if name == tasksmodule.Name && tasks != nil {
			return tasks.Handler(), true
		}
		return h, name == storesmodule.Name
	})
	gw := gateway.New(reg, backend, func() string { return "user:customer" }, c.Log, nil)
	if err := gw.Activate(storesManifest(t)); err != nil {
		t.Fatal(err)
	}
	if tasks != nil {
		if err := gw.Activate(tasksModuleManifest(t, tasks.FullManifest())); err != nil {
			t.Fatal(err)
		}
	}
	server := api.NewServer(reg, c)
	server.SetGateway(gw)
	return &storeModule{c, host, dir, reg, server}
}

func (s *storeModule) call(t *testing.T, path string, p registry.Params) (any, error) {
	t.Helper()
	cmd, ok := s.reg.Get(path)
	if !ok || cmd.HTTP == nil {
		t.Fatalf("missing route for %s", path)
	}
	rec := httptest.NewRecorder()
	s.server.Handler().ServeHTTP(rec, taskCommandRequest(t, cmd.HTTP, p))
	return decodeTaskAnswer(t, path, rec)
}

// Open the module database only for seeding or probing the isolated fixture.
func (s *storeModule) catalog(t *testing.T) *stores.Catalog {
	t.Helper()
	db, err := catalogdb.OpenDB(s.workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return stores.New(db, s.workdir, imageStore(s.Ctx))
}

func registerStore(t *testing.T, c *dispatch.Ctx, root string) {
	t.Helper()
	s := startStores(t, c, nil, nil)
	if _, err := s.call(t, "store.add", registry.Params{"name": "team", "source": root}); err != nil {
		t.Fatal(err)
	}
}

func checkStoreBuildDirEmpty(t *testing.T, c *dispatch.Ctx) {
	t.Helper()
	// The module cleans up the export and assembly after the stream closes.
	dir := filepath.Join(c.BaseDir, "modules", "stores", "workdir", "image-build")
	if !testutil.WaitFor(5*time.Second, func() bool {
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 0
	}) {
		t.Fatalf("Store build directory %s was not emptied", dir)
	}
}
