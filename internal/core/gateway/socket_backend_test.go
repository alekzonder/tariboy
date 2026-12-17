package gateway

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// unixModule serves h on a fresh unix socket and returns its path and a
// function that stops it and removes the socket.
func unixModule(t *testing.T, h http.Handler) (string, func()) {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "m.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = srv.Close()
			_ = os.Remove(sock)
		})
	}
	t.Cleanup(stop)
	return sock, stop
}

func TestSocketBackendSendsOverTheModuleSocket(t *testing.T) {
	t.Parallel()
	sock, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	}))
	var asked []string
	var mu sync.Mutex
	b := NewSocketBackend(func(module string) (string, bool) {
		mu.Lock()
		asked = append(asked, module)
		mu.Unlock()
		return sock, module == "mod"
	})
	for range 3 {
		req, _ := http.NewRequest("GET", "http://module/api/mod/x?a=1", nil)
		resp, err := b.Do("mod", req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || string(body) != "GET /api/mod/x?a=1" {
			t.Fatalf("%d %q", resp.StatusCode, body)
		}
	}
	if len(asked) != 3 {
		t.Fatalf("socketOf called %d times, want once per request", len(asked))
	}
	req, _ := http.NewRequest("GET", "http://module/api/other", nil)
	if _, err := b.Do("other", req); err == nil {
		t.Fatal("a module socketOf does not know must be an error")
	}
}

// A module that is not running, or whose socket is gone, makes the gateway
// answer 503 module_unavailable; once it serves again the route answers.
func TestSocketBackendUnavailableIs503(t *testing.T) {
	t.Parallel()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"result":{"from":"module"}}`)
	})
	sock, stop := unixModule(t, handler)
	var mu sync.Mutex
	running := true
	b := NewSocketBackend(func(string) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return sock, running
	})
	gw := New(dispatch.New(), b, func() string { return testPrincipal }, nil, nil)
	if err := gw.Activate(testManifest("mod")); err != nil {
		t.Fatal(err)
	}
	call := func() *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, httptest.NewRequest("POST", "/api/mod/items", strings.NewReader(`{"count":1}`)))
		return rr
	}
	if rr := call(); rr.Code != 200 || !strings.Contains(rr.Body.String(), "module") {
		t.Fatalf("serving: %d %s", rr.Code, rr.Body)
	}
	mu.Lock()
	running = false
	mu.Unlock()
	if rr := call(); rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), modproto.CodeModuleUnavailable) {
		t.Fatalf("not running: %d %s", rr.Code, rr.Body)
	}
	mu.Lock()
	running = true
	mu.Unlock()
	stop() // the process is gone: its socket no longer answers
	if rr := call(); rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), modproto.CodeModuleUnavailable) {
		t.Fatalf("socket gone: %d %s", rr.Code, rr.Body)
	}
	sock2, _ := unixModule(t, handler)
	mu.Lock()
	sock = sock2
	mu.Unlock()
	if rr := call(); rr.Code != 200 {
		t.Fatalf("serving again: %d %s", rr.Code, rr.Body)
	}
}

func TestTasksStartupToolDrain(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"response", "upload"} {
		t.Run(mode, func(t *testing.T) {
			finish := make(chan struct{})
			module, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.ReadAll(r.Body); err != nil {
					return
				}
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-finish:
				}
				_, _ = io.WriteString(w, "complete")
			}))
			released := make(chan struct{})
			gw := New(dispatch.New(), NewDrainingSocketBackend(nil, func(name string) (string, context.Context, func(), bool) {
				return module, t.Context(), func() { close(released) }, name == "mod"
			}), nil, nil, nil)
			if mode == "upload" {
				gw.AgentTimeout = 350 * time.Millisecond
			}
			if err := gw.Activate(testManifest("mod")); err != nil {
				t.Fatal(err)
			}
			tools, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gw.ServeAgent("worker", "")(w, r, hasOnly("mod"))
			}))
			conn, err := net.Dial("unix", tools)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			body := "{}"
			if mode == "upload" {
				body = "{"
			}
			_, err = io.WriteString(conn, "POST /tools/mod/run HTTP/1.1\r\nHost: unix\r\nContent-Length: 2\r\nConnection: close\r\n\r\n"+body)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "response" {
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				select {
				case <-released:
					t.Fatal("released at headers")
				default:
				}
				close(finish)
				if got, err := io.ReadAll(resp.Body); err != nil || string(got) != "complete" {
					t.Fatalf("body = %q %v", got, err)
				}
			}
			select {
			case <-released:
			case <-time.After(3 * time.Second):
				t.Fatal("request did not drain")
			}
		})
	}
}

func TestPublicSocketChecksLifeBeforeSending(t *testing.T) {
	var calls atomic.Int32
	sock, _ := unixModule(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"ok":true,"result":{}}`)
	}))
	g := serviceGateway(t, NewSocketBackend(func(string) (string, bool) { return sock, true }))
	provider := serviceModule("data")
	provider.Services[0].Public = true
	declaration := serviceManifest(t, provider)
	life := make(chan struct{})
	declaration.State.ServiceLife = life
	must(t, g.Activate(declaration))
	call := func() error {
		return g.CallPublicService(t.Context(), "consumer", "data", testService, servicePayload{}, &servicePayload{})
	}
	must(t, call())
	close(life)
	requireServiceUnavailable(t, call(), "data")
	if calls.Load() != 1 {
		t.Fatalf("requests sent %d, want one", calls.Load())
	}
}
