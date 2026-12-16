package gateway

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const buildPath = "/tools/image/build"
const buildTimeout = 120 * time.Millisecond

func buildSocket(t *testing.T, life context.Context, module http.HandlerFunc) (net.Conn, <-chan struct{}) {
	t.Helper()
	sock, _ := unixModule(t, module)
	released := make(chan struct{})
	b := NewDrainingSocketBackend(nil, func(name string) (string, context.Context, func(), bool) {
		return sock, life, func() { close(released) }, name == "stores"
	})
	gw := New(dispatch.New(), b, nil, nil, nil)
	gw.AgentTimeout = buildTimeout
	m := testManifest("stores")
	m.Capabilities = []string{"image-creator"}
	m.API.AgentRoutes = []modproto.AgentRoute{{Method: "POST", Path: buildPath, Capability: "image-creator"}}
	if err := gw.Activate(m); err != nil {
		t.Fatal(err)
	}
	tools, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gw.ServeAgent("creator", "")(w, r, hasOnly("image-creator"))
	}))
	conn, err := net.Dial("unix", tools)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	return conn, released
}

func postBuild(t *testing.T, conn net.Conn, n int, body string) {
	t.Helper()
	_, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: unix\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", buildPath, n, body)
	if err != nil {
		t.Fatal(err)
	}
}

func TestStoresAgentBuild(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"long", "shutdown", "failure"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			life, withdraw := context.WithCancel(t.Context())
			defer withdraw()
			finish := make(chan struct{}, 1)
			defer close(finish)
			const body = `{"name":"demo","path":"src"}`
			conn, released := buildSocket(t, life, func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil || string(raw) != body || r.Header.Get(modproto.HeaderAgent) != "creator" {
					t.Error("wrong request")
				}
				if mode == "shutdown" {
					withdraw()
				} else {
					<-time.After(2 * buildTimeout)
				}
				if mode == "failure" {
					c, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					c.Close()
					return
				}
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				select {
				case <-finish:
					_, _ = io.WriteString(w, "complete")
				case <-r.Context().Done():
				}
			})
			postBuild(t, conn, len(body), body)
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if mode != "failure" {
				select {
				case <-released:
					t.Fatal("released at response headers")
				default:
				}
				finish <- struct{}{}
			}
			raw, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "failure" {
				if resp.StatusCode != 503 || !strings.Contains(string(raw), modproto.CodeModuleUnavailable) {
					t.Fatalf("failure = %d %q", resp.StatusCode, raw)
				}
			} else if string(raw) != "complete" {
				t.Fatalf("response = %d %q", resp.StatusCode, raw)
			}
			select {
			case <-released:
			case <-time.After(time.Second):
				t.Fatal("did not release")
			}
		})
	}
}

func TestStoresAgentUploadRejected(t *testing.T) {
	t.Parallel()
	module := new(testModule)
	sock, _ := unixModule(t, module)
	b := NewDrainingSocketBackend(nil, func(string) (string, context.Context, func(), bool) { return sock, t.Context(), func() {}, true })
	gw := New(dispatch.New(), b, nil, nil, nil)
	r := httptest.NewRequest("POST", buildPath, strings.NewReader(strings.Repeat("x", 1<<20+1)))
	r.ContentLength = -1
	rr := httptest.NewRecorder()
	gw.serveAgentRoute(rr, r, moduleAgentRoute{Module: "stores", Route: modproto.AgentRoute{Method: "POST", Path: buildPath, Capability: "image-creator"}}, "creator", "")
	if rr.Code != 413 || len(module.Calls()) != 0 {
		t.Fatalf("oversized request returned %d, calls = %d", rr.Code, len(module.Calls()))
	}
}

func TestStoresAgentStalls(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"upload", "cancel upload", "caller", "withdraw", "module reply", "agent reply"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			life, withdraw := context.WithCancel(t.Context())
			defer withdraw()
			started := make(chan struct{})
			stopped := make(chan struct{})
			conn, released := buildSocket(t, life, func(w http.ResponseWriter, r *http.Request) {
				close(started)
				defer close(stopped)
				if _, err := io.ReadAll(r.Body); err != nil {
					return
				}
				switch mode {
				case "agent reply":
					_, _ = io.WriteString(w, strings.Repeat("x", 4<<20))
					return
				case "module reply":
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			})
			upload := strings.HasSuffix(mode, "upload")
			if upload {
				postBuild(t, conn, 3, "{}")
			} else {
				postBuild(t, conn, 2, "{}")
				select {
				case <-started:
				case <-time.After(time.Second):
					t.Fatal("did not start")
				}
			}
			switch mode {
			case "caller":
				conn.Close()
			case "withdraw":
				withdraw()
			case "cancel upload":
				withdraw()
				_, _ = io.WriteString(conn, " ")
			}
			select {
			case <-released:
			case <-time.After(time.Second):
				t.Fatal("did not release")
			}
			if upload {
				select {
				case <-started:
					t.Fatal("started a cancelled or incomplete upload")
				default:
				}
			} else {
				select {
				case <-stopped:
				case <-time.After(time.Second):
					t.Fatal("module did not stop")
				}
			}
		})
	}
}

func TestStoresAgentDeadlineScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, module, path string }{
		{"ordinary", "stores", buildPath},
		{"inactive", "stores", buildPath},
		{"other module", "other", buildPath},
		{"wrong capability", "stores", buildPath},
		{"other tool", "stores", "/tools/another"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sock, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "inactive" {
					t.Error("dispatched unavailable tool")
				}
				<-r.Context().Done()
			}))
			b := NewDrainingSocketBackend(func(string) (string, bool) { return sock, true }, func(string) (string, context.Context, func(), bool) {
				switch tc.name {
				case "ordinary":
					return "", nil, nil, true
				case "inactive":
					return "", nil, nil, false
				default:
					return sock, t.Context(), func() {}, true
				}
			})
			gw := New(dispatch.New(), b, nil, nil, nil)
			gw.AgentTimeout = buildTimeout
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			rr := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "POST", tc.path, nil)
			route := modproto.AgentRoute{Method: "POST", Path: tc.path, Capability: "image-creator"}
			if tc.name == "wrong capability" {
				route.Capability = "other"
			}
			gw.serveAgentRoute(rr, r, moduleAgentRoute{Module: tc.module, Route: route}, "creator", "")
			if rr.Code != 503 || ctx.Err() != nil || errorCode(t, rr.Body.Bytes()) != modproto.CodeModuleUnavailable {
				t.Fatalf("status %d, context %v", rr.Code, ctx.Err())
			}
		})
	}
}

// An empty POST fits in the HTTP transport's write buffer. WroteRequest
// runs before its final flush, which a non-reading pipe blocks completely.
func TestStoresAgentStalledModuleUpload(t *testing.T) {
	t.Parallel()
	client, module := net.Pipe()
	defer module.Close()
	defer client.Close()
	released := false
	backend := NewDrainingSocketBackend(nil, func(string) (string, context.Context, func(), bool) {
		return "stores.sock", t.Context(), func() { released = true }, true
	}).(*socketBackend)
	backend.transport("stores.sock").DialContext = func(context.Context, string, string) (net.Conn, error) { return client, nil }
	gw := New(dispatch.New(), backend, nil, nil, nil)
	gw.AgentTimeout = buildTimeout
	ctx, cancel := context.WithTimeout(t.Context(), 5*buildTimeout)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", buildPath, nil)
	rr := httptest.NewRecorder()
	gw.serveAgentRoute(rr, req, moduleAgentRoute{Module: "stores", Route: modproto.AgentRoute{Method: "POST", Path: buildPath, Capability: "image-creator"}}, "creator", "")
	if ctx.Err() != nil || !released || rr.Code != 503 {
		t.Fatalf("stalled flush: caller %v, released %t, status %d", ctx.Err(), released, rr.Code)
	}
}
