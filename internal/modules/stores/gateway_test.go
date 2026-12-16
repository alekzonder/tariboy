package stores_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/imageartifact"
	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestStoresGatewayContract(t *testing.T) {
	t.Parallel()
	mf, err := modulehost.StoresManifest("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	reg := commands.BuildRegistry()
	server := api.NewServer(reg, &dispatch.Ctx{})
	g := gateway.New(reg, nil, nil, nil, server.RouteTaken)
	g.AgentRouteTaken = agentapi.CoreRouteTaken
	if err := g.Activate(mf); err != nil {
		t.Fatal(err)
	}
	paths := []string{"store.add", "store.list", "store.show", "store.refresh", "store.auto", "store.ref", "store.remove"}
	if len(mf.API.Commands) != len(paths) {
		t.Fatalf("got %d commands", len(mf.API.Commands))
	}
	for i, path := range paths {
		got, ok := reg.Get(path)
		want := mf.API.Commands[i]
		if !ok || got.Module != stores.Name || want.Path != path || got.HTTP == nil ||
			got.HTTP.Method != want.HTTP.Method || got.HTTP.Path != want.HTTP.Path ||
			!reflect.DeepEqual(got.ResultSchema, want.ResultSchema) || !reflect.DeepEqual(got.Schemas, want.Schemas) {
			t.Fatalf("command %d (%s): got %+v, want %+v", i, path, got, want)
		}
	}
	raw := []modproto.Route{
		{Method: "GET", Path: "/api/images/{ref}/export"},
		{Method: "POST", Path: "/api/image-imports"},
		{Method: "POST", Path: "/api/image-imports/{id}/apply"},
	}
	tools := []modproto.AgentRoute{{Method: "POST", Path: "/tools/image/build", Capability: "image-creator"}}
	if !slices.Equal(mf.API.RawRoutes, raw) || !slices.Equal(mf.API.AgentRoutes, tools) {
		t.Fatalf("raw and agent routes: %+v %+v", mf.API.RawRoutes, mf.API.AgentRoutes)
	}
}

// Operator and tools requests reach the same core through the private socket.
type parityCore struct {
	*dispatch.Ctx
	manager          *loop.Manager
	images           *image.Store
	builds, removals atomic.Int32
}

func (c *parityCore) BuildAgentImage(ctx context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	c.builds.Add(1)
	if req.Agent != "creator" {
		return modproto.AgentImageBuildResult{}, fmt.Errorf("wrong caller %q", req.Agent)
	}
	return c.manager.BuildAgentImage(ctx, req)
}

func (c *parityCore) BuildAutoImage(context.Context, string) error {
	return fmt.Errorf("unexpected scheduled build")
}

func (c *parityCore) StoreRemoved(_ context.Context, req modproto.StoreRemovedRequest) error {
	c.removals.Add(1)
	return onboarding.MarkRemoved(c.Store, storeproto.Registration{Name: req.Name, Source: req.Source}, onboarding.DefaultStoreSource)
}

func startParityGateway(t *testing.T) (*parityCore, modkit.ServeConfig, runningStores) {
	t.Helper()
	base, runtime := t.TempDir(), testutil.ShortDir(t)
	t.Setenv("TARIBOY_BASE_DIR", base)
	t.Setenv("TARIBOY_RUNTIME_DIR", runtime)
	st := storetest.Open(t)
	agents := agent.NewStore(st)
	if err := agents.Create(agent.Agent{Name: "creator", ImageRef: "basic:latest", Capabilities: []string{"image-creator"}}); err != nil {
		t.Fatal(err)
	}
	images := &image.Store{Dir: filepath.Join(base, "images")}
	c := &parityCore{
		Ctx:     &dispatch.Ctx{BaseDir: base, Store: st, Log: slog.New(slog.DiscardHandler)},
		images:  images,
		manager: loop.NewManager(loop.ManagerConfig{Store: agents, AgentsDir: filepath.Join(base, "agents"), RuntimeDir: runtime, ImgStore: images}),
	}
	tokens := modulehost.NewTokenRegistry(nil)
	core := moduleapi.New(moduleapi.Config{
		Tokens: tokens, StoreCallbacks: c, LatestImages: images, Log: c.Log,
		ImageArtifacts: imageartifact.Service{Images: images, Provenance: imageprovenance.Store{DB: st.DB}},
	})
	ln, err := net.Listen("unix", filepath.Join(runtime, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: core.PrivateHandler()}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	// Only the host can mint a trusted test identity for the private API.
	modulesDir := filepath.Join(base, "modules")
	host := modulehost.NewHost(modulehost.HostConfig{Tokens: tokens, ModulesDir: modulesDir, EmbeddedSocketDir: runtime})
	t.Cleanup(host.StopAll)
	mf, err := modulehost.StoresManifest("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	env, err := host.AddEmbedded(modulehost.Manifest{Name: mf.Name, Version: mf.Version, ProtocolVersion: mf.ProtocolVersion, Permissions: mf.Permissions})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded(stores.Name) })
	cfg := modkit.ServeConfig{Socket: env.Socket, Workdir: filepath.Join(modulesDir, "stores", "workdir"), DaemonSocket: ln.Addr().String(), Token: env.Token}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return c, cfg, serveStores(t, ctx, modulesDir, cfg)
}

func gatewayRequest(t *testing.T, h http.Handler, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, status)
	}
	return w
}

func gatewayJSON(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("invalid reply %s: %v", w.Body, err)
	}
	return reply
}

func writeManifest(t *testing.T, dir, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte(manifest+"image_version: "+version+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

// Sequential because the module and Git read the process environment.
func TestStoresGatewayParity(t *testing.T) {
	c, _, s := startParityGateway(t)
	server := api.NewServer(commands.BuildRegistry(), c.Ctx)
	server.SetGateway(s.gateway)
	installed := server.Handler()
	for _, path := range []string{"/services/catalog.add", "/services/catalog.read", storeproto.OpenPath, storeproto.ConfirmPath, storeproto.CheckPath} {
		gatewayRequest(t, s.gateway, "POST", path, "{}", 404)
		r := httptest.NewRequest("POST", path, nil)
		if s.gateway.ServeAgent("creator", "")(httptest.NewRecorder(), r, func(string) bool { return true }) {
			t.Fatalf("%s exposed on tools socket", path)
		}
	}
	for _, name := range []string{storeproto.CatalogAddService, storeproto.CatalogReadService} {
		if err := s.gateway.CallModuleService(s.ctx, "tasks", stores.Name, name, struct{}{}, nil); !modproto.IsModuleUnavailable(err) {
			t.Fatalf("shared %s: %v", name, err)
		}
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(root, "store")
	writeManifest(t, filepath.Join(local, "images/reviewer"), "3.4.5")
	for _, dir := range []string{"images/broken", "workflows/broken"} {
		if err := os.MkdirAll(filepath.Join(local, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(t, filepath.Join(root, "versioned"), "1.2.0")
	if _, err := c.manager.BuildAgentImage(s.ctx, modproto.AgentImageBuildRequest{Agent: "creator", Name: "reviewer", Path: filepath.Join(root, "versioned")}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../core/commands/testdata/stores_responses.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]any
	if err := json.Unmarshal(bytes.ReplaceAll(data, []byte("$ROOT"), []byte(root)), &golden); err != nil {
		t.Fatal(err)
	}
	compare := func(label, method, path, body string, status int) {
		t.Helper()
		got := gatewayRequest(t, installed, method, path, body, status)
		reply := gatewayJSON(t, got)
		if status != 200 {
			if e, ok := modproto.DecodeServiceError(got.Body.Bytes(), status).(*modproto.ServiceError); !ok || e.Code == "" || e.Msg == "" {
				t.Fatalf("invalid error %d: %s", status, got.Body)
			}
			return
		}
		if label != "" && !reflect.DeepEqual(reply["result"], golden[label]) {
			t.Fatalf("%s: got %s, want %#v", label, got.Body, golden[label])
		}
	}
	add := fmt.Sprintf(`{"name":"team","source":%q}`, local)
	compare("store.list empty", "GET", "/api/stores", "", 200)
	compare("store.add", "POST", "/api/stores", add, 200)
	compare("", "POST", "/api/stores", add, 409)
	compare("store.list", "GET", "/api/stores", "", 200)
	compare("store.show", "GET", "/api/stores/team", "", 200)
	compare("store.refresh", "POST", "/api/stores/team/refresh", "", 200)
	compare("store.auto", "POST", "/api/stores/team/auto", `{"interval":45,"image":["reviewer"]}`, 200)
	compare("", "POST", "/api/stores/team/auto", `{"interval":30,"image":["reviewer","broken"]}`, 200)
	compare("store.auto off", "POST", "/api/stores/team/auto", `{"interval":0}`, 200)
	compare("store.remove", "DELETE", "/api/stores/team", "", 200)
	compare("", "DELETE", "/api/stores/team", "", 404)
	compare("", "GET", "/api/stores/team", "", 404)

	_, remote := localRepository(t, false)
	compare("", "POST", "/api/stores", fmt.Sprintf(`{"name":"repo","source":%q,"ref":"main"}`, remote), 200)
	compare("", "POST", "/api/stores/repo/ref", `{}`, 400)
	compare("", "POST", "/api/stores/repo/ref", `{"ref":"bad ref"}`, 400)
	compare("", "POST", "/api/stores/repo/ref", `{"ref":""}`, 200)
	compare("", "GET", "/api/stores/repo", "", 200)

	// Report a failed onboarding marker write after a successful deletion.
	if _, err := c.Store.DB.Exec(`CREATE TRIGGER fail_marker BEFORE INSERT ON daemon_config BEGIN SELECT RAISE(FAIL,'marker unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	compare("", "POST", "/api/stores", fmt.Sprintf(`{"name":"tariboy","source":%q}`, local), 200)
	compare("", "DELETE", "/api/stores/tariboy", "", 500)
	compare("", "GET", "/api/stores/tariboy", "", 404)
	if got := c.removals.Load(); got != 2 {
		t.Fatalf("removal callbacks = %d, want 2", got)
	}
}

// Sequential because the module uses the process environment.
func TestAgentGatewayParity(t *testing.T) {
	c, _, s := startParityGateway(t)
	dir := filepath.Join(c.BaseDir, "agents/creator/workdir/src")
	writeManifest(t, dir, "1.2.0")
	const path = "/tools/image/build"
	enabled := false
	tool := agentapi.NewServer(agentapi.Deps{
		Agent: "creator", ModuleRoute: s.gateway.ServeAgent("creator", "iteration"),
		CurrentCapabilities: func() []string {
			if enabled {
				return []string{"image-creator"}
			}
			return nil
		},
	}).Handler()
	check := func(body string, status int, code string, calls int32) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "POST", path, strings.NewReader(body))
		req.Header.Set(modproto.HeaderAgent, "other")
		got := httptest.NewRecorder()
		tool.ServeHTTP(got, req)
		if got.Code != status || c.builds.Load() != calls {
			t.Fatalf("got %d %s (%d calls), want %d (%d calls)", got.Code, got.Body, c.builds.Load(), status, calls)
		}
		if code != "" {
			if e, ok := modproto.DecodeServiceError(got.Body.Bytes(), status).(*modproto.ServiceError); !ok || e.Code != code {
				t.Fatalf("got %s, want %s", got.Body, code)
			}
		}
		return got
	}
	const build = `{"agent":"other","name":"demo","path":"src"}`
	check(build, 404, "capability_disabled", 0)
	enabled = true
	check(`{"name":"demo"}`, 400, "missing_args", 0)
	check(`{"name":"Bad Ref","path":"src"}`, 400, "build_failed", 1)
	missing := check(`{"name":"demo","path":"missing/Tariboyfile"}`, 400, "build_failed", 2)
	if !strings.Contains(missing.Body.String(), "no such file") {
		t.Fatalf("missing source: %s", missing.Body)
	}
	for i, tc := range []struct {
		body string
		tags []string
	}{
		{build, []string{"1.2.0", "latest"}},
		{fmt.Sprintf(`{"name":"demo","path":%q,"tag":"custom"}`, dir), []string{"custom"}},
	} {
		got := check(tc.body, 200, "", int32(i+3))
		var result modproto.AgentImageBuildResult
		if err := modproto.DecodeServiceResult(got.Body.Bytes(), &result); err != nil || result.Digest == "" || !slices.Equal(result.Tags, tc.tags) {
			t.Fatalf("build = %s, %v", got.Body, err)
		}
	}
	// The gateway admitted the tool, but the callback must check the current agent.
	agents := agent.NewStore(c.Store)
	ag, err := agents.Get("creator")
	if err != nil {
		t.Fatal(err)
	}
	ag.Capabilities = nil
	if err := agents.Update(ag); err != nil {
		t.Fatal(err)
	}
	check(build, 404, "capability_disabled", 5)
	s.gateway.Deactivate(stores.Name)
	unavailable := check(build, 503, "module_unavailable", 5)
	if !strings.Contains(unavailable.Body.String(), "module stores") {
		t.Fatalf("withdrawn tool: %s", unavailable.Body)
	}
	enabled = false
	check(build, 404, "capability_disabled", 5)
	var n int
	if err := c.Store.DB.QueryRow("SELECT count(*) FROM operations").Scan(&n); err != nil || n != 0 {
		t.Fatalf("operator operations = %d, %v", n, err)
	}
}

// Sequential because the module uses the process environment.
func TestArchiveGatewayParity(t *testing.T) {
	c, cfg, s := startParityGateway(t)
	dir := t.TempDir()
	writeManifest(t, dir, "1.2.0")
	built, err := c.manager.BuildAgentImage(s.ctx, modproto.AgentImageBuildRequest{Agent: "creator", Name: "demo", Path: dir})
	if err != nil {
		t.Fatal(err)
	}

	const export = "/api/images/demo:latest/export"
	server := api.NewServer(commands.BuildRegistry(), c.Ctx)
	server.SetGateway(s.gateway)
	installed := server.Handler()
	got := gatewayRequest(t, installed, "GET", export, "", 200)
	if got.Header().Get("Content-Type") != "application/gzip" ||
		got.Header().Get("Content-Disposition") != `attachment; filename="tariboy-image.tar.gz"` {
		t.Fatalf("export headers = %v", got.Header())
	}
	preview := gatewayRequest(t, installed, "POST", "/api/image-imports", got.Body.String(), 200)
	var staged imageportable.Preview
	if err := modproto.DecodeServiceResult(preview.Body.Bytes(), &staged); err != nil || staged.ImportID == "" || staged.Ref != "demo:latest" || staged.Digest != built.Digest {
		t.Fatalf("preview = %s, %v", preview.Body, err)
	}
	s.stop()
	next := serveStores(t, s.ctx, filepath.Join(c.BaseDir, "modules"), cfg)
	server.SetGateway(next.gateway)
	path := "/api/image-imports/" + staged.ImportID + "/apply"
	gatewayRequest(t, installed, "POST", path, `{"ref":"bare:latest"}`, 409)
	applied := gatewayRequest(t, installed, "POST", path, `{"ref":"demo:stable"}`, 200)
	var res imageportable.Result
	if err := modproto.DecodeServiceResult(applied.Body.Bytes(), &res); err != nil || res.Ref != "demo:stable" || res.Digest != built.Digest || res.Reused {
		t.Fatalf("apply = %s, %v", applied.Body, err)
	}
	if m, err := c.images.Inspect(image.Ref{Name: "demo", Tag: "stable"}); err != nil || m.Digest != built.Digest {
		t.Fatalf("published digest = %s, %v", m.Digest, err)
	}
	gatewayRequest(t, installed, "POST", path, "", 409)
	preview = gatewayRequest(t, installed, "POST", "/api/image-imports", got.Body.String(), 200)
	if err := modproto.DecodeServiceResult(preview.Body.Bytes(), &staged); err != nil {
		t.Fatal(err)
	}
	reused := gatewayRequest(t, installed, "POST", "/api/image-imports/"+staged.ImportID+"/apply", "", 200)
	if err := modproto.DecodeServiceResult(reused.Body.Bytes(), &res); err != nil || res.Ref != "demo:latest" || res.Digest != built.Digest || !res.Reused {
		t.Fatalf("reuse = %s, %v", reused.Body, err)
	}
	next.gateway.Deactivate(stores.Name)
	gatewayRequest(t, installed, "GET", export, "", 404)
	gatewayRequest(t, installed, "POST", "/api/image-imports", "", 404)
}
