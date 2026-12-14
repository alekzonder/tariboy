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

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/agentapi"
	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/commands"
	"github.com/alekzonder/tariboy/internal/gateway"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imageartifact"
	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/imageprovenance"
	"github.com/alekzonder/tariboy/internal/loop"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/onboarding"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func TestStoresGatewayContract(t *testing.T) {
	t.Parallel()
	installed := commands.BuildRegistry()
	mf, err := plugins.ManifestOf(stores.New("1.2.3", t.TempDir()).FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	if err := gateway.New(reg, nil, nil, nil, nil).Activate(mf); err != nil {
		t.Fatal(err)
	}
	paths := []string{"store.add", "store.list", "store.show", "store.refresh", "store.auto", "store.ref", "store.remove"}
	if len(mf.API.Commands) != len(paths) || len(reg.Groups()) != 1 {
		t.Fatalf("got %d commands and %d groups", len(mf.API.Commands), len(reg.Groups()))
	}
	for i, path := range paths {
		got, ok := reg.Get(path)
		want, found := installed.Get(path)
		if !ok || !found || mf.API.Commands[i].Path != path || !reflect.DeepEqual(got.HTTP, want.HTTP) ||
			!reflect.DeepEqual(got.ResultSchema, want.ResultSchema) || !reflect.DeepEqual(got.Schemas, want.Schemas) {
			t.Fatalf("command %d (%s): got %+v, want %+v", i, path, got, want)
		}
	}
	if got, want := reg.Tree()["store"], installed.Tree()["store"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("gateway help: %#v, want %#v", got, want)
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

// The installed operator and tools handlers and the module gateway have
// separate routers. Both use the same temporary core image store.
type parityCore struct {
	*registry.Ctx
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
	if err := agents.Create(agent.Agent{Name: "creator", ImageRef: "basic:latest", Plugins: []string{"image-creator"}}); err != nil {
		t.Fatal(err)
	}
	images := &image.Store{Dir: filepath.Join(base, "images")}
	c := &parityCore{
		Ctx:     &registry.Ctx{BaseDir: base, Store: st, Log: slog.New(slog.DiscardHandler)},
		images:  images,
		manager: loop.NewManager(loop.ManagerConfig{Store: agents, AgentsDir: filepath.Join(base, "agents"), RuntimeDir: runtime, ImgStore: images}),
	}
	tokens := plugins.NewTokenRegistry(nil)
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
	pluginsDir := filepath.Join(base, "plugins")
	host := plugins.NewHost(plugins.HostConfig{Tokens: tokens, PluginsDir: pluginsDir, EmbeddedSocketDir: runtime})
	t.Cleanup(host.StopAll)
	mf := stores.New("1.2.3", pluginsDir).FullManifest()
	env, err := host.AddEmbedded(plugins.Manifest{Name: mf.Name, Version: mf.Version, ProtocolVersion: mf.ProtocolVersion, Permissions: mf.Permissions})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded(stores.Name) })
	cfg := modkit.ServeConfig{Socket: env.Socket, Workdir: filepath.Join(pluginsDir, "stores", "workdir"), DaemonSocket: ln.Addr().String(), Token: env.Token}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	return c, cfg, serveStores(t, ctx, pluginsDir, cfg)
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
	c, cfg, s := startParityGateway(t)
	installed := api.NewServer(commands.BuildRegistry(), c.Ctx).Handler()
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
	data, err := os.ReadFile("../../commands/testdata/stores_responses.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]any
	if err := json.Unmarshal(bytes.ReplaceAll(data, []byte("$ROOT"), []byte(root)), &golden); err != nil {
		t.Fatal(err)
	}
	compare := func(label, method, path, body string, status int) {
		t.Helper()
		want := gatewayRequest(t, installed, method, path, body, status)
		got := gatewayRequest(t, s.gateway, method, path, body, status)
		// The two providers manage clones under different data roots.
		normalized := strings.ReplaceAll(got.Body.String(), cfg.Workdir, c.BaseDir)
		var reply map[string]any
		if err := json.Unmarshal([]byte(normalized), &reply); err != nil || !reflect.DeepEqual(reply, gatewayJSON(t, want)) {
			t.Fatalf("%s: got %s, want %s", label, got.Body, want.Body)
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

	// Fail the same onboarding marker write after each successful deletion.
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
	direct := agentapi.NewServer(agentapi.Deps{Agent: "creator", BuildImage: c.manager.BuildAgentImage, CurrentPlugins: func() []string {
		if enabled {
			return []string{"image-creator"}
		}
		return nil
	}}).Handler()
	tool := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set(modproto.HeaderAgent, "other")
		if !s.gateway.ServeAgent("creator", "iteration")(w, r, func(capability string) bool { return enabled && capability == "image-creator" }) {
			t.Fatal("agent route not registered")
		}
	})
	compare := func(body string, status int, calls int32) {
		t.Helper()
		want := gatewayRequest(t, direct, "POST", path, body, status)
		got := gatewayRequest(t, tool, "POST", path, body, status)
		if !reflect.DeepEqual(gatewayJSON(t, got), gatewayJSON(t, want)) || c.builds.Load() != calls {
			t.Fatalf("got %s (%d calls), want %s (%d calls)", got.Body, c.builds.Load(), want.Body, calls)
		}
	}
	const build = `{"agent":"other","name":"demo","path":"src"}`
	compare(build, 404, 0)
	enabled = true
	compare(`{"name":"demo"}`, 400, 0)
	compare(`{"name":"Bad Ref","path":"src"}`, 400, 1)
	compare(build, 200, 2)
	compare(fmt.Sprintf(`{"name":"demo","path":%q,"tag":"custom"}`, dir), 200, 3)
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
	installed := api.NewServer(registry.New(), c.Ctx).Handler()
	want := gatewayRequest(t, installed, "GET", export, "", 200)
	got := gatewayRequest(t, s.gateway, "GET", export, "", 200)
	for _, key := range []string{"Content-Type", "Content-Disposition"} {
		if x, y := got.Header().Get(key), want.Header().Get(key); x == "" || x != y {
			t.Fatalf("%s = %q, want %q", key, x, y)
		}
	}
	if !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
		t.Fatal("portable archive differs from installed export")
	}
	preview := gatewayRequest(t, s.gateway, "POST", "/api/image-imports", got.Body.String(), 200)
	var staged imageportable.Preview
	if err := modproto.DecodeServiceResult(preview.Body.Bytes(), &staged); err != nil || staged.ImportID == "" || staged.Ref != "demo:latest" || staged.Digest != built.Digest {
		t.Fatalf("preview = %s, %v", preview.Body, err)
	}
	s.stop()
	next := serveStores(t, s.ctx, filepath.Join(c.BaseDir, "plugins"), cfg)
	applied := gatewayRequest(t, next.gateway, "POST", "/api/image-imports/"+staged.ImportID+"/apply", `{"ref":"demo:stable"}`, 200)
	var res imageportable.Result
	if err := modproto.DecodeServiceResult(applied.Body.Bytes(), &res); err != nil || res.Ref != "demo:stable" || res.Digest != built.Digest || res.Reused {
		t.Fatalf("apply = %s, %v", applied.Body, err)
	}
	if m, err := c.images.Inspect(image.Ref{Name: "demo", Tag: "stable"}); err != nil || m.Digest != built.Digest {
		t.Fatalf("published digest = %s, %v", m.Digest, err)
	}
}
