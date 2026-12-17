package rpckit

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHTTPProtocol(t *testing.T) {
	t.Parallel()
	var r Registry
	check(t, Register(&r, "double", double))
	check(t, Register(&r, "fail", func(context.Context, struct{}) (int, error) { return 0, errors.New("secret") }))
	for _, tc := range []struct {
		body, id string
		code     int
	}{
		{"{", "null", -32700},
		{`{"jsonrpc":"1.0","method":"double"}`, "null", -32600},
		{`{"jsonrpc":"2.0","method":"double","id":true}`, "null", -32600},
		{`{"jsonrpc":"2.0","method":"fail","id":null}`, "null", -32603},
		{`{"jsonrpc":"2.0","method":"missing","id":"abc"}`, `"abc"`, -32601},
		{`{"jsonrpc":"2.0","method":"double","params":false,"id":9007199254740993}`, "9007199254740993", -32602},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(tc.body)))
		var reply struct {
			ID    json.RawMessage
			Error *Error
		}
		check(t, json.Unmarshal(w.Body.Bytes(), &reply))
		if string(reply.ID) != tc.id || reply.Error == nil || reply.Error.Code != tc.code || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s => %s", tc.body, w.Body)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(strings.Repeat("x", MaxMessageSize+1))))
	if w.Code != 413 {
		t.Fatal(w.Code)
	}
}

type identity struct{}

func pair(t *testing.T, r, client *Registry) (*HTTPClient, *Peer) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rpc-")
	check(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := dir + "/socket"
	l, err := net.Listen("unix", socket)
	check(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.ServeHTTP(w, q.WithContext(context.WithValue(q.Context(), identity{}, "caller")))
	})}
	go server.Serve(l)
	t.Cleanup(func() { server.Close() })
	c := UnixClient(socket)
	p, err := Dial(t.Context(), "ws://local/", c, nil, client)
	check(t, err)
	t.Cleanup(func() { p.Close() })
	return &HTTPClient{Client: c, URL: "http://local/"}, p
}

func TestBothTransports(t *testing.T) {
	t.Parallel()
	var r Registry
	type tag struct{}
	r.SetRequestContext(func(ctx context.Context) context.Context { return context.WithValue(ctx, tag{}, true) })
	messages := make(chan string, 2)
	r.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		if ctx.Value(identity{}) != "caller" || ctx.Value(tag{}) != true {
			return nil, errors.New("lost caller")
		}
		switch method {
		case "publish":
			messages <- string(params)
		case "private":
			return nil, &Error{Code: 123, Message: "denied"}
		}
		return string(params), nil
	})
	h, p := pair(t, &r, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, c := range []interface {
		Call(context.Context, string, any, any) error
		Notify(context.Context, string, any) error
	}{h, p} {
		var got string
		check(t, c.Call(ctx, "dynamic", input{8}, &got))
		if got != `{"value":8}` {
			t.Fatal(got)
		}
		err := c.Call(ctx, "private", nil, nil)
		if e, ok := errors.AsType[*Error](err); !ok || e.Code != 123 || e.Message != "denied" {
			t.Fatal(err)
		}
		check(t, c.Notify(ctx, "publish", input{2}))
		select {
		case msg := <-messages:
			if msg != `{"value":2}` {
				t.Fatal(msg)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestBidirectionalCancellation(t *testing.T) {
	t.Parallel()
	var r, client Registry
	started, stopped := make(chan struct{}), make(chan struct{})
	check(t, Register(&client, "double", double))
	check(t, Register(&r, "reverse", func(ctx context.Context, in input) (int, error) {
		var result int
		err := PeerFromContext(ctx).Call(ctx, "double", in, &result)
		return result, err
	}))
	check(t, Register(&r, "wait", func(ctx context.Context, _ struct{}) (int, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return 0, ctx.Err()
	}))
	_, p := pair(t, &r, &client)
	ctx, end := context.WithTimeout(t.Context(), 5*time.Second)
	defer end()
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Call(wait, "wait", nil, nil) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			var got int
			if err := p.Call(ctx, "reverse", input{i}, &got); err != nil || got != 2*i {
				t.Errorf("%d: %d %v", i, got, err)
			}
		})
	}
	wg.Wait()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestSubscriptionOverflowDisconnects(t *testing.T) {
	t.Parallel()
	var r Registry
	remote := make(chan *Peer, 1)
	check(t, Register(&r, "start", func(ctx context.Context, _ struct{}) (bool, error) { remote <- PeerFromContext(ctx); return true, nil }))
	_, p := pair(t, &r, nil)
	ch, stop, err := p.Subscribe("change")
	check(t, err)
	defer stop()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	check(t, p.Call(ctx, "start", nil, nil))
	sender := <-remote
	for i := range cap(ch) + 1 {
		check(t, sender.Notify(ctx, "change", input{i}))
	}
	select {
	case <-p.Done():
	case <-ctx.Done():
		t.Fatal("subscription silently dropped messages")
	}
}

func TestWrongResponseID(t *testing.T) {
	t.Parallel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":42}`)) }))
	defer s.Close()
	c := HTTPClient{Client: s.Client(), URL: s.URL}
	if c.Call(t.Context(), "read", nil, nil) == nil {
		t.Fatal("accepted wrong id")
	}
}

func TestBatch(t *testing.T) {
	t.Parallel()
	var r Registry
	check(t, Register(&r, "double", double))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(`[{"jsonrpc":"2.0","method":"double"},{"jsonrpc":"2.0","method":"double","params":{"value":3},"id":4},42]`)))
	var out []struct {
		Result int
		Error  *Error
	}
	check(t, json.Unmarshal(w.Body.Bytes(), &out))
	if len(out) != 2 || out[0].Result != 6 || out[1].Error == nil || out[1].Error.Code != -32600 {
		t.Fatal(w.Body)
	}
}

func TestPeerDisconnectReleasesCalls(t *testing.T) {
	t.Parallel()
	var r Registry
	remote := make(chan *Peer, 1)
	check(t, Register(&r, "wait", func(ctx context.Context, _ struct{}) (bool, error) {
		remote <- PeerFromContext(ctx)
		<-ctx.Done()
		return false, ctx.Err()
	}))
	_, p := pair(t, &r, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Call(ctx, "wait", nil, nil) }()
	select {
	case server := <-remote:
		server.Close()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := <-done; !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}

func TestSubscriptionOrderAndStop(t *testing.T) {
	t.Parallel()
	var r Registry
	_, p := pair(t, &r, nil)
	updates, stop, err := p.Subscribe("change")
	check(t, err)
	defer stop()
	check(t, Register(&r, "begin", func(ctx context.Context, _ struct{}) (bool, error) {
		for i := range 3 {
			if err := PeerFromContext(ctx).Notify(ctx, "change", input{i}); err != nil {
				return false, err
			}
		}
		return true, nil
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	check(t, p.Call(ctx, "begin", nil, nil))
	for _, want := range []string{`{"value":0}`, `{"value":1}`, `{"value":2}`} {
		select {
		case got := <-updates:
			if string(got) != want {
				t.Fatal(string(got))
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	stop()
	check(t, p.Call(ctx, "begin", nil, nil))
	if len(updates) != 0 {
		t.Fatal("delivery after unsubscribe")
	}
}

func TestBatchCountsAgainstInboundLimit(t *testing.T) {
	t.Parallel()
	var r Registry
	started := make(chan struct{}, 2)
	check(t, Register(&r, "hold", func(ctx context.Context, _ struct{}) (int, error) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
		}
		<-ctx.Done()
		return 0, ctx.Err()
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, p := pair(t, &r, nil)
	batch := make([]request, maxConcurrent)
	for i := range batch {
		batch[i] = request{Version: "2.0", Method: "hold", ID: id(uint64(i))}
	}
	check(t, p.enqueue(batch))
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	check(t, p.Notify(ctx, "hold", nil))
	select {
	case <-started:
		t.Fatal("ran past limit")
	case <-p.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestHTTPRedirectCannotReplayWrites(t *testing.T) {
	t.Parallel()
	for _, code := range []int{307, 308} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/second" {
				t.Errorf("%d replayed %s at second endpoint", code, r.Method)
				return
			}
			http.Redirect(w, r, "/second", code)
		}))
		defer s.Close()
		c := HTTPClient{URL: s.URL, Client: s.Client()}
		if err := c.Call(t.Context(), "write", nil, nil); err == nil {
			t.Errorf("%d accepted call redirect", code)
		}
		if err := c.Notify(t.Context(), "write", nil); err == nil {
			t.Errorf("%d accepted notification redirect", code)
		}
		if c.Client.CheckRedirect != nil {
			t.Error("modified shared HTTP client")
		}
	}
}

func TestLongCallWaitsForPublishedResult(t *testing.T) {
	t.Parallel()
	var r Registry
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	check(t, Register(&r, "publish", func(handler context.Context, _ struct{}) (int, error) {
		cancel()
		<-handler.Done()
		time.Sleep(6 * time.Second)
		return 42, nil
	}))
	_, peer := pair(t, &r, nil)
	var got int
	check(t, peer.Call(WithLongCall(ctx, "publish"), "publish", nil, &got))
	if got != 42 {
		t.Fatal(got)
	}
}
