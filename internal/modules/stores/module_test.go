package stores

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	readPath     = "/services/" + storeproto.CatalogReadService
	addPath      = "/services/" + storeproto.CatalogAddService
	snapshotPath = "/hooks/" + modproto.HookDataSnapshot
)

func moduleRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(modproto.HeaderCaller, "core")
	return r
}

func moduleCall(t *testing.T, h http.Handler, method, path, body string, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, moduleRequest(method, path, body))
	if w.Code != want {
		t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body, want)
	}
	if want == 503 {
		expectSourceError(t, w.Result(), 503, modproto.CodeModuleUnavailable)
	}
	return w.Body.String()
}

func checkUnavailable(t *testing.T, h http.Handler) {
	t.Helper()
	for _, name := range []string{"add", "list", "show", "refresh", "auto", "ref", "remove"} {
		moduleCall(t, h, "POST", "/commands/store."+name, "{}", 503)
	}
	moduleCall(t, h, "POST", "/tools/image/build", "{}", 503)
	moduleCall(t, h, "GET", "/api/images/demo:latest/export", "", 503)
	moduleCall(t, h, "POST", "/api/image-imports", "", 503)
	moduleCall(t, h, "POST", "/api/image-imports/preview/apply", "", 503)
	moduleCall(t, h, "POST", readPath, `{"setup":false}`, 503)
	moduleCall(t, h, "POST", addPath, `{"name":"a","source":"/missing","ref":""}`, 503)
	moduleCall(t, h, "POST", snapshotPath, fmt.Sprintf(`{"dir":%q}`, t.TempDir()), 503)
	for _, path := range []string{storeproto.OpenPath, storeproto.ConfirmPath, storeproto.CheckPath} {
		moduleCall(t, h, "POST", path, "{}", 503)
	}
}

func TestModuleManifestAndFailedStart(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	m := New("1.2.3", filepath.Join(root, "modules"))
	mf := m.FullManifest()
	if mf.Name != "stores" || mf.Version != "1.2.3" || mf.Exec != "tariboy-module-stores" || mf.ProtocolVersion != 2 ||
		!slices.Equal(mf.Permissions, []string{"images.latest", "stores.callbacks", "images.portable"}) ||
		!slices.Equal(mf.Hooks, []string{"data.snapshot"}) || !slices.Equal(mf.Capabilities, []string{"image-creator"}) ||
		!slices.Equal(mf.API.RawRoutes, archiveRoutes()) ||
		!slices.Equal(mf.API.AgentRoutes, []modproto.AgentRoute{{Method: "POST", Path: "/tools/image/build", Capability: "image-creator"}}) ||
		!slices.Equal(mf.API.Groups, []modproto.Group{{Path: "store", Summary: "Register and inspect image Stores"}}) {
		t.Fatalf("manifest: %+v", mf)
	}
	checkCommandManifest(t, mf.API.Commands)
	if got := mf.API.ServiceRoutes; len(got) != 2 || got[0].Name != "catalog.add" || got[1].Name != "catalog.read" || got[0].ModuleCallable || got[1].ModuleCallable {
		t.Fatalf("services: %+v", got)
	}
	h := m.Handler()
	moduleCall(t, h, "GET", "/health", "", 200)
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("manifest touched disk: %v, %v", entries, err)
	}
	checkUnavailable(t, h)
	moduleCall(t, h, "POST", "/api/images/demo:latest/export", "{}", 404)
	moduleCall(t, h, "GET", "/api/image-imports", "", 404)
	moduleCall(t, h, "GET", "/api/image-imports/preview/apply", "", 404)
	for _, path := range []string{storeproto.OpenPath, storeproto.ConfirmPath, storeproto.CheckPath, readPath, addPath, snapshotPath} {
		moduleCall(t, h, "GET", path, "", 404)
		moduleCall(t, h, "POST", path+"/extra", "{}", 404)
	}
	env := modkit.Env{Workdir: root, Core: modkit.NewClient("", "")}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for _, dir := range []string{"", "relative"} {
		if err := New("1.2.3", dir).Start(ctx, env); err == nil {
			t.Fatalf("accepted modules directory %q", dir)
		}
	}
	sourceFile(t, filepath.Join(root, catalogdb.DatabaseName), "invalid database")
	if err := m.Start(ctx, env); err == nil {
		t.Fatal("opened corrupt catalog")
	}
	select {
	case <-m.Ready():
		t.Fatal("failed start signalled ready")
	default:
	}
	checkUnavailable(t, h)
}

type autoCore struct {
	modkit.Core
	archiveCore
	build   func(context.Context, modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error)
	calls   chan string
	finish  chan struct{}
	removed func(context.Context, modproto.StoreRemovedRequest) error
}

func (c *autoCore) LatestImages(_ context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	var result modproto.LatestImagesResponse
	for _, name := range req.Names {
		result.Rows = append(result.Rows, modproto.LatestImage{Name: name, Status: "built", Version: "1.0.0"})
	}
	return result, nil
}

func (c *autoCore) StoreRemoved(ctx context.Context, req modproto.StoreRemovedRequest) error {
	return c.removed(ctx, req)
}

func (c *autoCore) BuildAgentImage(ctx context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	return c.build(ctx, req)
}

func (c *autoCore) BuildAutoImage(ctx context.Context, selector string) error {
	c.calls <- selector
	<-ctx.Done()
	<-c.finish
	return ctx.Err()
}

// Sequential because the catalog lock is process-wide. The fake clock drives
// the production ticker and the callback stays pending during shutdown.
func TestModuleAutomaticBuildAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		core := &autoCore{calls: make(chan string, 2), finish: make(chan struct{})}
		finish := sync.OnceFunc(func() { close(core.finish) })
		defer finish()
		env := modkit.Env{Workdir: t.TempDir(), Core: core}
		m := New("1.2.3", t.TempDir())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- m.Start(ctx, env) }()
		select {
		case <-m.Ready():
		case err := <-done:
			t.Fatalf("start: %v", err)
		}
		other := t.TempDir()
		if err := m.Start(ctx, modkit.Env{Workdir: other, Core: core}); err == nil {
			t.Fatal("started the same module twice")
		}
		if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
			t.Fatalf("duplicate start touched another workdir: %v, %v", entries, err)
		}
		catalog := m.current.catalog
		root := t.TempDir()
		sourceFile(t, filepath.Join(root, "images/demo/Tariboyfile.yaml"), "schema_version: 2\nimage_version: 2.0.0\ncapabilities: []\nprompts: []\n")
		h := m.Handler()
		moduleCall(t, h, "POST", addPath, fmt.Sprintf(`{"name":"team","source":%q,"ref":""}`, root), 200)
		if _, err := catalog.SetAuto(ctx, "team", 1, []string{"demo"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(59 * time.Second) // virtual time
		synctest.Wait()
		if len(core.calls) != 0 {
			t.Fatal("early automatic cycle")
		}
		time.Sleep(time.Second) // virtual time
		synctest.Wait()
		if len(core.calls) != 1 || <-core.calls != "team/demo" {
			t.Fatal("expected one team/demo automatic build at the first tick")
		}

		openDone := make(chan struct{}, 2)
		open := func(w http.ResponseWriter) {
			h.ServeHTTP(w, moduleRequest("POST", storeproto.OpenPath, `{"kind":"image","selector":"team/demo"}`))
			openDone <- struct{}{}
		}
		stream := httptest.NewRecorder()
		go open(stream)
		synctest.Wait()
		var pre storeproto.SourceEvent
		if err := json.Unmarshal(stream.Body.Bytes(), &pre); err != nil || pre.Event != "preflight" {
			t.Fatalf("preflight %s: %v", stream.Body, err)
		}
		id := fmt.Sprintf(`{"id":%q}`, pre.ID)
		moduleCall(t, m.Handler(), "POST", storeproto.ConfirmPath, id, 200)
		synctest.Wait()
		moduleCall(t, m.Handler(), "POST", storeproto.CheckPath, id, 200)
		moduleCall(t, h, "POST", readPath, `{"setup":false}`, 200)
		pending := &openingSource{ResponseRecorder: httptest.NewRecorder(), reading: make(chan struct{})}
		go open(pending)
		<-pending.reading
		cancel()
		synctest.Wait()
		checkUnavailable(t, h)
		if len(openDone) != 2 {
			t.Fatal("still serving sources after cancellation")
		}
		if err := catalog.DB.Ping(); err != nil {
			t.Fatalf("closed before callback returned: %v", err)
		}
		finish()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if err := catalog.DB.Ping(); err == nil {
			t.Fatal("database still open")
		}
		checkUnavailable(t, h)
	})
}

type openingSource struct {
	*httptest.ResponseRecorder
	reading chan struct{}
}

func (w *openingSource) SetReadDeadline(deadline time.Time) error {
	if deadline.IsZero() {
		close(w.reading)
	}
	return nil
}

func TestModuleCatalogPerWorkdir(t *testing.T) {
	t.Parallel()
	first, other, root := t.TempDir(), t.TempDir(), t.TempDir()
	for i, dir := range []string{first, other, first} {
		m := New("1.2.3", t.TempDir())
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() { done <- m.Start(ctx, modkit.Env{Workdir: dir, Core: modkit.NewClient("", "")}) }()
		select {
		case <-m.Ready():
		case err := <-done:
			cancel()
			t.Fatalf("start: %v", err)
		}
		h := m.Handler()
		if i == 0 {
			moduleCall(t, h, "POST", addPath, fmt.Sprintf(`{"name":"team","source":%q,"ref":""}`, root), 200)
		}
		body := moduleCall(t, h, "POST", readPath, `{"setup":false}`, 200)
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var result storeproto.CatalogReadResult
		if err := modproto.DecodeServiceResult([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		var want []storeproto.RegistrationSource
		if dir == first {
			want = []storeproto.RegistrationSource{{Name: "team", Source: root}}
		}
		if !slices.Equal(result.Registrations, want) {
			t.Fatalf("catalog %s: %v", dir, result)
		}
	}
}

func TestModuleShutdownWithStalledClient(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/sources/open", "/tools/image/build", "/api/image-imports", "/api/image-imports/preview/apply"} {
		t.Run(path, func(t *testing.T) {
			testShutdownWithStalledUpload(t, path)
		})
	}
}

func testShutdownWithStalledUpload(t *testing.T, path string) {
	socket := filepath.Join(testutil.ShortDir(t), "stores.sock")
	m := New("1.2.3", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- modkit.Serve(ctx, m.Module, m.Start, modkit.ServeConfig{Socket: socket, Workdir: filepath.Dir(socket)})
	}()
	select {
	case <-m.Ready():
	case err := <-done:
		t.Fatalf("start: %v", err)
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	identity := "X-Tariboy-Caller: operator"
	switch path {
	case "/tools/image/build":
		identity = "X-Tariboy-Caller: agent\r\nX-Tariboy-Agent: creator"
	case "/sources/open":
		identity = "X-Tariboy-Caller: core"
	}
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: module\r\n%s\r\nContent-Length: 42\r\nExpect: 100-continue\r\n\r\n", path, identity)
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("waiting for body: %q, %v", line, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown waiting for upload")
	}
}
