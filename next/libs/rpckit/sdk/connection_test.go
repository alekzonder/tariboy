package sdk

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/coder/websocket"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func client(t *testing.T, url string, options Options) *Connection {
	t.Helper()
	c, err := New(url, options)
	check(t, err)
	t.Cleanup(func() { c.Close() })
	return c
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
	}
	panic("unreachable")
}

func catalog(w http.ResponseWriter, version string) {
	fmt.Fprintf(w, `{"x-tariboy-apis":{"core":%q,"sample":"3.1.0"},"methods":[
  {"name":"core.list","x-tariboy-transports":["http","ws"],"x-tariboy-watch":{"subscribe":"daemon.watch"}},
  {"name":"core.write","x-tariboy-transports":["http","ws"]},
  {"name":"sample.items.list","x-tariboy-transports":["http","ws"],"x-tariboy-watch":{"subscribe":"daemon.watch"}},
  {"name":"daemon.watch","x-tariboy-transports":["ws"]},
  {"name":"daemon.unwatch","x-tariboy-transports":["ws"]},
  {"name":"core.thread.watch","x-tariboy-transports":["ws"]},
  {"name":"daemon.changed","x-tariboy-transports":["ws"],"x-tariboy-direction":"server-to-client"}
 ]}`, version)
}

func TestOperator(t *testing.T) {
	var reads, writes, versions atomic.Int32
	r := new(rpckit.Registry)
	r.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "core.write" {
			writes.Add(1)
			rpckit.PeerFromContext(ctx).Close()
		}
		return rpckit.APIVersion(ctx), nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong credentials")
		}
		switch q.URL.Path {
		case "/api/local/openrpc.json":
			reads.Add(1)
			catalog(w, fmt.Sprintf("%d.0.0", versions.Load()+1))
		case "/api/local/rpc":
			r.ServeHTTP(w, q)
		default:
			t.Error(q.URL.Path)
		}
	}))
	defer server.Close()
	c := client(t, server.URL+"/api/local/", Options{Bearer: "test"})
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	var result string
	for _, req := range []context.Context{ctx, WithWebSocket(ctx)} {
		check(t, c.Call(req, "core.list", struct{}{}, &result))
		if result != "1.0.0" {
			t.Fatal(result)
		}
	}
	check(t, c.Call(rpckit.WithAPIVersion(ctx, "3.0.1"), "sample.items.list", nil, &result))
	if result != "3.0.1" || reads.Load() != 1 {
		t.Fatal(result, reads.Load())
	}
	if err := c.Call(WithWebSocket(ctx), "core.write", nil, nil); err == nil {
		t.Fatal("lost write succeeded")
	}
	check(t, c.Reconnect(ctx))
	if writes.Load() != 1 || reads.Load() != 2 {
		t.Fatal(writes.Load(), reads.Load())
	}
	versions.Add(1)
	check(t, c.Refresh(ctx))
	for _, method := range []string{"core.list", "missing.method", "daemon.changed"} {
		if err := c.Call(WithWebSocket(ctx), method, nil, nil); !errors.Is(err, ErrIncompatible) {
			t.Fatal(method, err)
		}
	}
}

func TestLogin(t *testing.T) {
	var redirect atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if len(q.TLS.PeerCertificates) == 0 {
			t.Error("missing client certificate")
		}
		if q.URL.Path == "/proxy/login" {
			if q.Header.Get("Authorization") != "" {
				t.Error("credential leak")
			}
			fmt.Fprint(w, `{"token":"session"}`)
			return
		}
		if q.Header.Get("Authorization") != "Bearer session" {
			t.Error("missing session")
		}
		switch q.URL.Path {
		case "/proxy/auth":
			fmt.Fprint(w, `{"status":"ok"}`)
		case "/proxy/openrpc.json":
			http.Redirect(w, q, "/outside", http.StatusTemporaryRedirect)
		default:
			redirect.Add(1)
		}
	}))
	server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	server.StartTLS()
	defer server.Close()
	transport := server.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.Certificates = server.TLS.Certificates
	c := client(t, server.URL+"/proxy", Options{Session: true, Client: &http.Client{Transport: transport}})
	ctx := t.Context()
	if c.Refresh(ctx) == nil {
		t.Fatal("anonymous fallback")
	}
	var out struct{ Token string }
	check(t, c.HTTP(ctx, "/login", map[string]string{"user": "a", "password": "b"}, &out))
	if out.Token != "session" {
		t.Fatal(out)
	}
	if err := c.Refresh(ctx); err == nil || redirect.Load() != 0 {
		t.Fatal(err, redirect.Load())
	}
	if c.HTTP(ctx, "//other.example/", nil, nil) == nil {
		t.Fatal("accepted foreign target")
	}
	check(t, c.HTTP(ctx, "/auth", map[string]string{"action": "logout"}, nil))
	if c.Refresh(ctx) == nil {
		t.Fatal("retained credentials")
	}
}

func TestWatchReconnect(t *testing.T) {
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	var stops atomic.Int32
	var cleanup []func() error
	for _, target := range []string{"a", "b"} {
		var r rpckit.Registry
		r.SetFallback(func(ctx context.Context, m string, raw json.RawMessage) (any, error) {
			var p struct {
				ID, Method string
				After      uint64
				RunID      string `json:"run_id"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return false, err
			}
			peer := rpckit.PeerFromContext(ctx)
			switch m {
			case "daemon.unwatch":
				stops.Add(1)
				return true, nil
			case "daemon.watch":
				if p.Method != "core.list" {
					t.Error("missing watch method")
				}
				return true, peer.Notify(ctx, "daemon.changed", map[string]string{"id": p.ID, "result": target})
			case "core.thread.watch":
				if p.After != 0 && p.RunID != "run" {
					t.Error("missing cursor")
				}
				return true, peer.Notify(ctx, "core.thread.events", map[string]any{"id": p.ID, "run_id": "run", "seq": p.After + 1, "gap": false, "events": []string{target}})
			}
			return false, errors.New("unexpected call")
		})
		mux := http.NewServeMux()
		mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, q *http.Request) { catalog(w, "1.0.0") })
		mux.Handle("/rpc", &r)
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		c := client(t, srv.URL, Options{Anonymous: true})
		got := make(chan string, 8)
		fail := func(err error) { t.Error(err) }
		stop, err := Watch(ctx, c, "core.list", struct{}{}, func(v string) { got <- v }, fail)
		check(t, err)
		if await(t, got) != target {
			t.Fatal("crossed targets")
		}
		type batch struct {
			Seq    uint64
			Events []string
		}
		stopThread, err := Watch(ctx, c, "core.thread.watch", map[string]string{"id": "common"}, func(b batch) { got <- fmt.Sprint(b.Events[0], b.Seq) }, fail)
		check(t, err)
		if await(t, got) != target+"1" {
			t.Fatal("missing thread batch")
		}
		check(t, c.Reconnect(ctx))
		first, second := await(t, got), await(t, got)
		if !((first == target && second == target+"2") || (first == target+"2" && second == target)) {
			t.Fatal(first, second)
		}
		cleanup = append(cleanup, stop, stop, stopThread)
	}
	for _, stop := range cleanup {
		check(t, stop())
	}
	if stops.Load() != 4 {
		t.Fatal(stops.Load())
	}
}

func TestTerminal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Path != "/prefix/terminal" || q.URL.Query().Get("id") != "it&id" || q.URL.Query().Get("cols") != "80" {
			t.Error(q.URL)
		}
		ws, err := websocket.Accept(w, q, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		typ, data, err := ws.Read(q.Context())
		if err != nil || typ != websocket.MessageText || !strings.Contains(string(data), `"rows":50`) {
			t.Error(err, string(data))
		}
		typ, data, err = ws.Read(q.Context())
		if err != nil || typ != websocket.MessageBinary {
			t.Error(err)
		}
		if err := ws.Write(q.Context(), typ, data); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	c := client(t, server.URL+"/prefix", Options{Anonymous: true})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	term, err := c.Terminal(ctx, "it&id", 80, 24)
	check(t, err)
	defer term.Close()
	if term.Resize(ctx, 1, 65536) == nil || term.Write(ctx, make([]byte, 65537)) == nil {
		t.Fatal("invalid input")
	}
	check(t, term.Resize(ctx, 10, 50))
	check(t, term.Write(ctx, []byte("echo")))
	out, err := term.Read(ctx)
	check(t, err)
	if string(out) != "echo" {
		t.Fatal(string(out))
	}
}

func TestSessionDenialRetiresStreams(t *testing.T) {
	var r rpckit.Registry
	r.SetFallback(func(context.Context, string, json.RawMessage) (any, error) { return true, nil })
	var closed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if closed.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if q.URL.Path == "/openrpc.json" {
			catalog(w, "1.0.0")
			return
		}
		r.ServeHTTP(w, q)
	}))
	defer srv.Close()
	c := client(t, srv.URL, Options{Bearer: "fake"})
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	failures := make(chan error, 2)
	_, err := Watch(ctx, c, "core.list", nil, func(string) {}, func(err error) { failures <- err })
	check(t, err)
	closed.Store(true)
	if err := c.Refresh(ctx); err == nil {
		t.Fatal("lost access")
	}
	if e, ok := errors.AsType[*HTTPError](await(t, failures)); !ok || e.Status != http.StatusForbidden {
		t.Fatal(e)
	}
	if err := c.Reconnect(ctx); !errors.Is(err, ErrCredentials) {
		t.Fatal(err)
	}
}

func TestCancelAndWatchLimit(t *testing.T) {
	var reg rpckit.Registry
	entered, stopped := make(chan struct{}), make(chan struct{})
	reg.SetFallback(func(ctx context.Context, m string, _ json.RawMessage) (any, error) {
		if m == "core.write" {
			close(entered)
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		}
		return true, nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { catalog(w, "1.0.0") })
	mux.Handle("/rpc", &reg)
	server := httptest.NewServer(mux)
	defer server.Close()
	c := client(t, server.URL, Options{Anonymous: true})
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	pending, cancel := context.WithCancel(WithWebSocket(ctx))
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Call(pending, "core.write", nil, nil) }()
	await(t, entered)
	cancel()
	if err := await(t, done); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	await(t, stopped)
	for i := range 17 {
		_, err := Watch(ctx, c, "core.list", map[string]int{"page": i}, func(string) {}, func(error) {})
		if i < 16 {
			check(t, err)
		} else if !errors.Is(err, rpckit.ErrBusy) {
			t.Fatal("watch limit", err)
		}
	}
}

func TestThreadGapAndInvalidBatch(t *testing.T) {
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	var reg rpckit.Registry
	peers := make(chan *rpckit.Peer, 1)
	requests := make(chan cursor, 2)
	reg.SetFallback(func(ctx context.Context, m string, raw json.RawMessage) (any, error) {
		if m == "core.thread.watch" {
			var in cursor
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			requests <- in
			peers <- rpckit.PeerFromContext(ctx)
		}
		return true, nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { catalog(w, "1.0.0") })
	mux.Handle("/rpc", &reg)
	server := httptest.NewServer(mux)
	defer server.Close()
	c := client(t, server.URL, Options{Anonymous: true})
	type batch struct{ Events []struct{ Seq uint64 } }
	delivered := make(chan batch, 3)
	failures := make(chan error, 3)
	_, err := Watch(ctx, c, threadWatch, map[string]any{"id": "a", "run_id": "old", "after": 5}, func(v batch) { delivered <- v }, func(e error) { failures <- e })
	check(t, err)
	p := await(t, peers)
	check(t, p.Notify(ctx, "core.thread.events", json.RawMessage(`{"id":"a","seq":1,"gap":false,"run_id":"new","events":[{}]}`)))
	if !errors.Is(await(t, failures), ErrGap) {
		t.Fatal("missing gap error")
	}
	await(t, delivered)
	await(t, requests)
	check(t, p.Notify(ctx, "core.thread.events", json.RawMessage(`{"id":"a","seq":2,"gap":false,"run_id":"new","events":[{"Seq":"bad"}]}`)))
	if _, ok := errors.AsType[*json.UnmarshalTypeError](await(t, failures)); !ok {
		t.Fatal("expected typed decode error")
	}
	check(t, c.Reconnect(ctx))
	if got := await(t, requests); got.After != 1 || got.RunID != "new" {
		t.Errorf("skipping undelivered batch on reconnect: %+v", got)
	}
	p = await(t, peers)
	check(t, p.Notify(ctx, "core.thread.events", json.RawMessage(`{"id":"a"}`)))
	if err := await(t, failures); errors.Is(err, ErrGap) {
		t.Fatal("accepted malformed thread event")
	}
	if len(delivered) != 0 {
		t.Fatal("delivered malformed batch")
	}
}

func TestDocumentAndTicket(t *testing.T) {
	paths := []string{"/openrpc.json", "/openapi.json", "/api/core/openrpc.json", "/api/modules/sample-name/openrpc.json"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer test" {
			t.Error("wrong credentials")
		}
		if q.URL.Path == "/root/ws-ticket" {
			if q.Method != http.MethodPost || q.Header.Get("Origin") != "http://"+q.Host {
				t.Error(q.Method, q.Header.Get("Origin"))
			}
		} else if q.Method != http.MethodGet || !slices.Contains(paths, strings.TrimPrefix(q.URL.Path, "/root")) {
			t.Error(q.Method, q.URL)
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer server.Close()
	c := client(t, server.URL+"/root/", Options{Bearer: "test"})
	for _, path := range paths {
		var doc struct{ OK bool }
		check(t, c.Document(t.Context(), path, &doc))
		if !doc.OK {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"//host/openrpc.json", "/api/modules/../openrpc.json", "/api/modules/sample%2Fx/openrpc.json", "/api/modules/core/openrpc.json", "/openrpc.json?token=test", "/auth", "/rpc"} {
		if err := c.Document(t.Context(), path, nil); err == nil {
			t.Error("accepted", path)
		}
	}
	check(t, c.HTTP(t.Context(), "/ws-ticket", map[string]string{"target": "rpc"}, nil))
	if _, err := New("http://local", Options{Client: &http.Client{Transport: http.DefaultTransport}, Bearer: "test"}); err == nil {
		t.Error("non-loopback plaintext accepted")
	}
}

func TestSharedProviderWatch(t *testing.T) {
	var calls atomic.Int32
	var r rpckit.Registry
	r.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		calls.Add(1)
		if method == "daemon.unwatch" {
			return true, nil
		}
		var in struct{ ID string }
		if err := json.Unmarshal(params, &in); err != nil {
			return false, err
		}
		return true, rpckit.PeerFromContext(ctx).Notify(ctx, "daemon.changed", map[string]string{"id": in.ID, "result": "value"})
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { catalog(w, "1.0.0") })
	mux.Handle("/rpc", &r)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(t, srv.URL, Options{Anonymous: true})
	ctx := rpckit.WithAPIVersion(t.Context(), "3.1.0")
	got := make(chan string, 2)
	subscribe := func() func() error {
		stop, err := Watch(ctx, c, "sample.items.list", nil, func(v string) { got <- v }, func(err error) { t.Error(err) })
		check(t, err)
		if await(t, got) != "value" {
			t.Fatal("missing snapshot")
		}
		return stop
	}
	a, b := subscribe(), subscribe()
	check(t, a())
	check(t, a())
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	check(t, b())
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestWatchStopAtCapacity(t *testing.T) {
	var reg rpckit.Registry
	entered, release := make(chan struct{}, 32), make(chan struct{})
	var stops atomic.Int32
	reg.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		switch method {
		case "core.write":
			entered <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case "daemon.unwatch":
			stops.Add(1)
		}
		return true, nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { catalog(w, "1.0.0") })
	mux.Handle("/rpc", &reg)
	server := httptest.NewServer(mux)
	defer server.Close()
	c := client(t, server.URL, Options{Anonymous: true})
	ctx := WithWebSocket(rpckit.WithAPIVersion(t.Context(), "1.0.0"))
	stop, err := Watch(ctx, c, "core.list", nil, func(string) {}, func(error) {})
	check(t, err)
	done := make(chan error, 32)
	for range 32 {
		go func() { done <- c.Call(ctx, "core.write", nil, nil) }()
	}
	for range 32 {
		await(t, entered)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- stop() }()
	select {
	case err := <-stopped:
		close(release)
		t.Fatal("stop returned at capacity", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	for range 32 {
		check(t, await(t, done))
	}
	check(t, await(t, stopped))
	check(t, stop())
	if stops.Load() != 1 || len(entered) != 0 {
		t.Fatal("unwatches or extra writes", stops.Load(), len(entered))
	}
}

func TestReplaySerializesError(t *testing.T) {
	c := client(t, "http://127.0.0.1", Options{Anonymous: true})
	s, err := c.current()
	check(t, err)
	w := &watch{method: "core.list", params: json.RawMessage("{}"), latest: json.RawMessage(`"value"`), listeners: map[*listener]bool{}}
	s.watches["existing"] = w
	entered, release := make(chan struct{}), make(chan struct{})
	failed := make(chan error, 1)
	done := make(chan error, 1)
	go func() {
		_, err := Watch(t.Context(), c, w.method, nil, func(string) { close(entered); <-release }, func(err error) { failed <- err })
		done <- err
	}()
	await(t, entered)
	go s.fail(w, context.Canceled)
	select {
	case <-failed:
		close(release)
		t.Fatal("error callback overlapped replay")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	check(t, await(t, done))
	if !errors.Is(await(t, failed), context.Canceled) {
		t.Fatal("missing failure")
	}
}

func TestThreadTerminal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.URL.Query().Get("id") != "thread_a" || q.URL.Query().Get("run_id") != "run_a" {
			t.Error(q.URL)
		}
		ws, err := websocket.Accept(w, q, nil)
		if err != nil {
			t.Error(err)
			return
		}
		ws.CloseNow()
	}))
	defer server.Close()
	c := client(t, server.URL, Options{Anonymous: true})
	term, err := c.ThreadTerminal(t.Context(), "thread_a", "run_a", 80, 24)
	check(t, err)
	term.Close()
}

func TestAdminCatalogLocalOnly(t *testing.T) {
	for _, base := range []string{"http://example.org", "https://127.0.0.1:5555", "http://localhost:5555", "http://127.0.0.1:5555/path"} {
		if _, err := NewAdmin(base, "private", &http.Client{Transport: http.DefaultTransport}, `{"x-tariboy-apis":{"core":"1.8.0"},"methods":[{"name":"core.list"}]}`); err == nil {
			t.Fatal(base)
		}
	}
}
