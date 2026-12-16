package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/events"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func testServer(t *testing.T) (*Server, *http.Client) {
	t.Helper()
	reg := dispatch.New()
	reg.Register(dispatch.Command{
		Path: "daemon.status", Summary: "status",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/daemon/status"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			return map[string]any{"version": c.Version}, nil
		},
	})
	reg.Register(dispatch.Command{
		Path: "wild", Summary: "wildcard capture",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/wild/{ref}/files/{path...}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			return map[string]any{"ref": p.Params["ref"], "path": p.Params["path"]}, nil
		},
	})
	reg.Register(dispatch.Command{
		Path: "echo", Summary: "echo",
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/echo"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			if p.Params["boom"] == true {
				return nil, UserError{Code: "boom", Msg: "boom requested"}
			}
			if p.Params["crash"] == true {
				return nil, errors.New("internal detail")
			}
			return p.Params, nil
		},
	})
	cctx := &dispatch.Ctx{Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), StartedAt: time.Now()}
	srv := NewServer(reg, cctx)

	sock := filepath.Join(t.TempDir(), "d.sock")
	go srv.ServeUnix(sock)
	t.Cleanup(func() { srv.Shutdown(context.Background()) })

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", sock)
		},
	}}
	// wait for socket
	if !testutil.WaitFor(2*time.Second, func() bool {
		resp, err := client.Get("http://unix/api/help.json")
		if err == nil {
			resp.Body.Close()
		}
		return err == nil
	}) {
		t.Fatal("server did not start")
	}
	return srv, client
}

func get(t *testing.T, c *http.Client, url string) (int, map[string]any) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, m
}

func TestTrailingWildcardRoute(t *testing.T) {
	t.Parallel()
	_, c := testServer(t)
	code, m := get(t, c, "http://unix/api/wild/demo:latest/files/skills/my/helper.md")
	if code != 200 || m["ok"] != true {
		t.Fatalf("code=%d body=%v", code, m)
	}
	res := m["result"].(map[string]any)
	if res["ref"] != "demo:latest" || res["path"] != "skills/my/helper.md" {
		t.Fatalf("wildcard capture wrong: %v", res)
	}
}

func TestStatusRoute(t *testing.T) {
	t.Parallel()
	_, c := testServer(t)
	code, m := get(t, c, "http://unix/api/daemon/status")
	if code != 200 || m["ok"] != true {
		t.Fatalf("code=%d body=%v", code, m)
	}
	if m["result"].(map[string]any)["version"] != "test" {
		t.Fatalf("bad result: %v", m)
	}
}

func TestPostParamsAndErrors(t *testing.T) {
	t.Parallel()
	_, c := testServer(t)
	resp, err := c.Post("http://unix/api/echo", "application/json", strings.NewReader(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m["result"].(map[string]any)["x"] != float64(1) {
		t.Fatalf("echo lost params: %v", m)
	}

	resp, _ = c.Post("http://unix/api/echo", "application/json", strings.NewReader(`{"boom":true}`))
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if resp.StatusCode != 400 || m["error"].(map[string]any)["code"] != "boom" {
		t.Fatalf("user error mapping wrong: %d %v", resp.StatusCode, m)
	}

	resp, _ = c.Post("http://unix/api/echo", "application/json", strings.NewReader(`{"crash":true}`))
	json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if resp.StatusCode != 500 || m["error"].(map[string]any)["code"] != "internal" {
		t.Fatalf("internal error mapping wrong: %d %v", resp.StatusCode, m)
	}
	if strings.Contains(m["error"].(map[string]any)["message"].(string), "internal detail") {
		t.Fatal("internal error message leaked")
	}
}

func TestDispatchBindsDeclaredArguments(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	called := false
	reg.Register(dispatch.Command{
		Path: "typed", Summary: "typed",
		Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}, {Name: "limit", Type: registry.Int}},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/typed"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			called = true
			return map[string]any{"limit": p.Int("limit")}, nil
		},
	})
	srv := NewServer(reg, &dispatch.Ctx{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	for body, want := range map[string]string{`{}`: "missing_param", `{"name":"a","limit":"abc"}`: "invalid_param"} {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest("POST", "/api/typed", strings.NewReader(body)))
		var env struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.Unmarshal(rr.Body.Bytes(), &env)
		if rr.Code != http.StatusBadRequest || env.Error.Code != want {
			t.Fatalf("%s: status %d body %s, want 400 %s", body, rr.Code, rr.Body, want)
		}
	}
	if called {
		t.Fatal("an invalid request reached the handler")
	}
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest("POST", "/api/typed", strings.NewReader(`{"name":"a","limit":"3"}`)))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"limit":3`) {
		t.Fatalf("status %d body %s", rr.Code, rr.Body)
	}
}

func TestUnknownRoute(t *testing.T) {
	t.Parallel()
	_, c := testServer(t)
	code, m := get(t, c, "http://unix/api/nope")
	if code != 404 || m["ok"] != false {
		t.Fatalf("code=%d body=%v", code, m)
	}
}

func TestRawFileUploadStreamsAboveFormerLimit(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	srv := NewServer(dispatch.New(), &dispatch.Ctx{BaseDir: base, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	body := bytes.NewReader(make([]byte, 17<<20))
	req := httptest.NewRequest(http.MethodPut, "/api/files/raw?name=large.bin", body)
	rr := httptest.NewRecorder()

	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Result UploadResult `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(env.Result.Abs)
	if err != nil || info.Size() != 17<<20 || info.Mode().Perm() != 0o600 {
		t.Fatalf("uploaded file = %+v, err = %v", info, err)
	}
	if env.Result.Bytes != 17<<20 || filepath.Base(env.Result.Path) != "large.bin" {
		t.Fatalf("result = %+v", env.Result)
	}
}

func TestRawFileUploadRejectsDeclaredOversizeBeforeReading(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	srv := NewServer(dispatch.New(), &dispatch.Ctx{BaseDir: base, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	body := strings.NewReader("unread")
	req := httptest.NewRequest(http.MethodPut, "/api/files/raw?name=large.bin", body)
	req.ContentLength = 1<<30 + 1
	rr := httptest.NewRecorder()

	srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge || body.Len() != len("unread") {
		t.Fatalf("status = %d, unread = %d, body = %s", rr.Code, body.Len(), rr.Body.String())
	}
	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 0 {
		t.Fatalf("oversized request wrote files: %v, %v", entries, err)
	}
}

func TestSaveUploadedFileRemovesUnknownLengthOverflow(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	_, err := SaveUploadedFile(base, "large.bin", strings.NewReader("12345"), 4)
	var userErr UserError
	if !errors.As(err, &userErr) || userErr.Code != "too_large" {
		t.Fatalf("error = %v", err)
	}
	entries, readErr := os.ReadDir(filepath.Join(base, "files"))
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("partial upload remains: %v, %v", entries, readErr)
	}
}

func TestHelpAndOpenAPI(t *testing.T) {
	t.Parallel()
	_, c := testServer(t)
	code, m := get(t, c, "http://unix/api/help.json")
	if code != 200 || m["result"].(map[string]any)["daemon"] == nil {
		t.Fatalf("help.json: %d %v", code, m)
	}
	code, _ = get(t, c, "http://unix/api/openapi.json")
	if code != 200 {
		t.Fatalf("openapi.json: %d", code)
	}
}

type openAPITypedResult struct {
	Name string `json:"name"`
}

// Catches a result type declared with registry.WithResult not reaching the
// generated spec as a component and a 200 response reference.
func TestOpenAPIIncludesTypedResultComponent(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	if err := reg.Register(registry.WithResult[openAPITypedResult](dispatch.Command{
		Path: "typed.get", Summary: "typed",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/typed"},
		Handler: func(*dispatch.Ctx, registry.Request) (any, error) { return openAPITypedResult{}, nil },
	})); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(reg, &dispatch.Ctx{Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/openapi.json", nil))
	var body struct {
		Result struct {
			Paths map[string]map[string]struct {
				Responses map[string]struct {
					Content map[string]struct {
						Schema struct{ Properties map[string]map[string]any }
					}
				}
			}
			Components struct{ Schemas map[string]map[string]any }
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Result.Components.Schemas["openAPITypedResult"]["type"] != "object" {
		t.Fatalf("components = %#v", body.Result.Components.Schemas)
	}
	result := body.Result.Paths["/api/typed"]["get"].Responses["200"].Content["application/json"].Schema.Properties["result"]
	if result["$ref"] != "#/components/schemas/openAPITypedResult" {
		t.Fatalf("200 result schema = %#v", result)
	}
}

func TestOpenAPIRepeatableArgIsArray(t *testing.T) {
	t.Parallel()
	schema := openAPIArgSchema(registry.Arg{Name: "tag", Type: registry.String, Repeatable: true, Help: "target tags"})
	items, _ := schema["items"].(map[string]any)
	if schema["type"] != "array" || items["type"] != "string" {
		t.Fatalf("repeatable schema = %#v, want string array", schema)
	}
}

func TestDispatchMergesPathValue(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	reg.Register(dispatch.Command{
		Path: "agent.status", Summary: "s",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/status"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			return map[string]any{"name": p.Params["name"]}, nil
		},
	})
	cctx := &dispatch.Ctx{Version: "t", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := NewServer(reg, cctx)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/api/agents/smoke/status", nil))
	if !strings.Contains(rr.Body.String(), `"name":"smoke"`) {
		t.Fatalf("path value not merged: %s", rr.Body.String())
	}
}

type fakeEventSource struct{ ch chan events.Event }

func (f *fakeEventSource) Subscribe(string, []string) (<-chan events.Event, func()) {
	return f.ch, func() {}
}

func TestSSEStream(t *testing.T) {
	t.Parallel()
	// Unbuffered: the second send returns only once the handler loop has
	// received it, that is after it wrote and flushed the first event.
	src := &fakeEventSource{ch: make(chan events.Event)}
	reg := dispatch.New()
	cctx := &dispatch.Ctx{Version: "t", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := NewServer(reg, cctx)
	srv.SetEventSource(src)

	req := httptest.NewRequest("GET", "/api/agents/smoke/events?types=message", nil)
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()

	done := make(chan struct{})
	go func() { srv.Handler().ServeHTTP(rr, req); close(done) }()
	src.ch <- events.Event{Agent: "smoke", Type: "message", Data: map[string]any{"id": "m1"}}
	src.ch <- events.Event{Agent: "smoke", Type: "message", Data: map[string]any{"id": "m2"}}
	cancel()
	<-done
	if !strings.Contains(rr.Body.String(), "data:") || !strings.Contains(rr.Body.String(), "m1") {
		t.Fatalf("SSE body = %q", rr.Body.String())
	}
}

func TestAccessLogRecordsStatus(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	reg := dispatch.New()
	cctx := &dispatch.Ctx{Version: "t", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := NewServer(reg, cctx)
	srv.SetAccessLog(slog.New(slog.NewTextHandler(&buf, nil)))

	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/api/nope", nil))
	if !strings.Contains(buf.String(), "status=404") {
		t.Fatalf("access log missing status: %q", buf.String())
	}
}

// The module-facing routes must all be mounted on the mux, not just handled by
// the module API's internal switch: a handler that exists but is never
// registered here 404s before it runs. GET /api/module/watches (the §6.2 pull
// path providers reconcile from at startup) regressed exactly this way.
func TestModuleRoutesMounted(t *testing.T) {
	t.Parallel()
	reg := dispatch.New()
	cctx := &dispatch.Ctx{Version: "t", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := NewServer(reg, cctx)
	var seen []string
	srv.SetModuleMailAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		WriteOK(w, map[string]any{"ok": true})
	}))
	h := srv.Handler()
	cases := []struct{ method, path string }{
		{"POST", "/api/module/mail"},
	}
	for _, c := range cases {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(c.method, c.path, nil))
		if rr.Code == http.StatusNotFound {
			t.Fatalf("route %s %s not mounted (404) — module handler never reached", c.method, c.path)
		}
	}
	if len(seen) != len(cases) {
		t.Fatalf("module handler saw %v, want all of %+v", seen, cases)
	}
}

// The module API is mounted at /api/module/v1/ for every method and path
// below it; before it is installed the prefix answers the plain JSON 404.
func TestModuleAPIMounted(t *testing.T) {
	t.Parallel()
	cctx := &dispatch.Ctx{Version: "t", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := NewServer(dispatch.New(), cctx)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/api/module/v1/agents", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("before SetModuleAPI = %d", rr.Code)
	}
	var seen []string
	srv.SetModuleAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		WriteOK(w, map[string]any{"ok": true})
	}))
	h := srv.Handler()
	for _, c := range [][2]string{{"POST", "/api/module/v1/mail/send"}, {"GET", "/api/module/v1/agents/alice"}} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(c[0], c[1], nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("%s %s = %d", c[0], c[1], rr.Code)
		}
	}
	if len(seen) != 2 {
		t.Fatalf("module handler saw %v", seen)
	}
}
