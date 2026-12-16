package commands

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modules/compose"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func composeManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	mf, err := modulehost.ComposeManifest(version.Version)
	if err != nil {
		t.Fatal(err)
	}
	mf.State.OperatorDeadlines = bundled.ComposeOperatorDeadlines()
	return mf
}

// Model an installation with automatic setup off and no Stores provider.
type setupFixture struct{ bundled.SetupCallbacks }

func (setupFixture) SetupClaim(context.Context) (modproto.SetupClaimResult, error) {
	return modproto.SetupClaimResult{Source: modproto.DefaultStoreSource}, nil
}
func (setupFixture) SetupFacts(context.Context) (modproto.SetupFactsResult, error) {
	return modproto.SetupFactsResult{Tags: []modproto.SetupTag{}}, nil
}
func (setupFixture) SetupTools(context.Context) (modproto.SetupToolsResult, error) {
	return modproto.SetupToolsResult{Harnesses: []modproto.SetupTool{{Name: "stub", Found: true}}}, nil
}
func (setupFixture) SetupCatalog(context.Context, modproto.SetupCatalogRequest) (modproto.SetupCatalogResult, error) {
	return modproto.SetupCatalogResult{}, modproto.ModuleUnavailable("stores")
}

type composeFixture struct {
	http.Handler
	reg *dispatch.Registry
}

func startCompose(t *testing.T, c *dispatch.Ctx) composeFixture {
	t.Helper()
	c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	client := moduleapitest.NewComposeClient(t, moduleapi.Config{
		GroupServices: c.GroupServices,
		Agents:        moduleapi.NewStoreReader(agent.NewStore(c.Store)),
		Private:       bundled.PrivateHandlers{Team: TeamCallbacks{Ctx: c}, Setup: setupFixture{}},
	})
	m := compose.New(version.Version)
	env := modkit.Env{Workdir: t.TempDir(), Core: client}
	done := make(chan error, 1)
	go func() { done <- m.Start(t.Context(), env) }()
	select {
	case err := <-done:
		t.Fatalf("Compose stopped before readiness: %v", err)
	case <-m.Ready():
	}
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	handler := m.Handler()
	reg := BuildRegistry()
	gw := gateway.New(reg, gateway.NewHandlerBackend(func(name string) (http.Handler, bool) { return handler, name == compose.Name }), func() string { return "user:customer" }, c.Log, nil)
	if err := gw.Activate(composeManifest(t)); err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(reg, c)
	srv.SetGateway(gw)
	return composeFixture{srv.Handler(), reg}
}

func (f composeFixture) call(t *testing.T, path string, p registry.Params) (any, error) {
	t.Helper()
	cmd, ok := f.reg.Get(path)
	if !ok || cmd.HTTP == nil {
		t.Fatalf("missing route for %s", path)
	}
	rec := httptest.NewRecorder()
	f.ServeHTTP(rec, taskCommandRequest(t, cmd.HTTP, p))
	return decodeTaskAnswer(t, path, rec)
}
