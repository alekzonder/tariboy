package transport

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/coder/websocket"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestUnixRPC(t *testing.T) {
	r := new(rpckit.Registry)
	r.SetFallback(func(ctx context.Context, m string, p json.RawMessage) (any, error) { return m, nil })
	started, stopped := make(chan struct{}), make(chan struct{})
	check(t, rpckit.Register(r, "wait", func(ctx context.Context, in struct{}) (bool, error) {
		close(started)
		defer close(stopped)
		<-ctx.Done()
		return false, ctx.Err()
	}))
	s, err := New(&core.Runtime{}, r, nil, Access{Kind: Unix}, nil)
	check(t, err)
	defer s.Close()
	l, err := net.Listen("unix", t.TempDir()+"/rpc")
	check(t, err)
	h := &http.Server{Handler: s}
	defer h.Close()
	go h.Serve(l)
	client := rpckit.UnixClient(l.Addr().String())
	defer client.CloseIdleConnections()
	c := &rpckit.HTTPClient{URL: "http://local/rpc", Client: client}
	p, err := rpckit.Dial(t.Context(), "ws://local/rpc", client, nil, nil)
	check(t, err)
	defer p.Close()
	for _, call := range []func(context.Context, string, any, any) error{c.Call, p.Call} {
		var out string
		check(t, call(t.Context(), "ext.service.read", nil, &out))
		if out != "ext.service.read" {
			t.Fatal(out)
		}
		if call(t.Context(), "daemon.watch", map[string]string{"method": "ext.service.read", "id": "a"}, nil) == nil {
			t.Fatal("unlisted watch")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go p.Call(ctx, "wait", nil, nil)
	await(t, started)
	cancel()
	await(t, stopped)
	s.Close()
	await(t, p.Done())
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
		panic("unreachable")
	}
}

var auth = http.Header{"Authorization": {"Bearer valid"}}

func serve(t *testing.T, r *rpckit.Registry, bus core.EventStream) (*Server, string, string) {
	token := t.TempDir() + "/token"
	check(t, os.WriteFile(token, []byte("valid\n"), 0600))
	s, err := New(&core.Runtime{Events: bus}, r, map[string][]string{"read": {"test."}}, Access{Kind: Legacy, TokenFile: token}, nil)
	check(t, err)
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	t.Cleanup(s.Close)
	return s, "ws" + strings.TrimPrefix(h.URL, "http"), token
}

func TestTCP(t *testing.T) {
	s, url, token := serve(t, new(rpckit.Registry), nil)
	for _, origin := range []string{"null", "http://evil", "http://localhost", "https://user@localhost"} {
		h := auth.Clone()
		h.Set("Origin", origin)
		if p, err := rpckit.Dial(t.Context(), url+"/rpc", nil, h, nil); err == nil {
			p.Close()
			t.Fatal(origin)
		}
	}
	if p, err := rpckit.Dial(t.Context(), url+"/rpc", nil, nil, nil); err == nil {
		p.Close()
		t.Fatal("missing bearer")
	}
	for _, tc := range []struct {
		host, remote string
		want         int
	}{
		{"localhost", "192.0.2.1:12", 403}, {"evil", "127.0.0.1:12", 403}, {"localhost", "[::1]:12", 200}} {
		q := httptest.NewRequest("POST", "http://"+tc.host+"/rpc", strings.NewReader("{}"))
		q.RemoteAddr = tc.remote
		q.Header = auth.Clone()
		q.Header.Set("Origin", "http://"+tc.host)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, q)
		if w.Code != tc.want {
			t.Fatal(tc, w.Code)
		}
	}
	check(t, os.Symlink(token, token+"link"))
	if _, err := config.ReadToken(token + "link"); err == nil {
		t.Fatal("symlink")
	}
	check(t, os.Chmod(token, 0644))
	if _, err := config.ReadToken(token); err == nil {
		t.Fatal("public token")
	}
}

type feed struct {
	core.EventStream
	subscriptions chan chan core.Event
}

func (f feed) Subscribe() (<-chan core.Event, func()) {
	ch := make(chan core.Event, 10)
	f.subscriptions <- ch
	return ch, func() {}
}

func TestWatch(t *testing.T) {
	f := feed{subscriptions: make(chan chan core.Event, 5)}
	r := new(rpckit.Registry)
	reads := make(chan chan int, 1)
	check(t, rpckit.Register(r, "read", func(ctx context.Context, in struct{}) (int, error) {
		reply := make(chan int, 1)
		reads <- reply
		select {
		case v := <-reply:
			return v, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}))
	_, url, token := serve(t, r, f)
	watch := map[string]string{"method": "read", "id": "a"}
	connect := func() (*rpckit.Peer, <-chan json.RawMessage, chan core.Event) {
		p, err := rpckit.Dial(t.Context(), url+"/rpc", nil, auth, nil)
		check(t, err)
		t.Cleanup(func() { p.Close() })
		updates, _, err := p.Subscribe("daemon.changed")
		check(t, err)
		go p.Call(t.Context(), "daemon.watch", watch, nil)
		return p, updates, await(t, f.subscriptions)
	}
	p, updates, events := connect()
	first := await(t, reads)
	for range 5 {
		events <- core.Event{Name: "test.write"}
	}
	first <- 1
	want := func(v string) {
		if msg := string(await(t, updates)); msg != `{"id":"a","result":`+v+"}" {
			t.Fatal(msg)
		}
	}
	want("1")
	await(t, reads) <- 1
	close(events)
	await(t, f.subscriptions)
	await(t, reads) <- 2
	want("2")
	var ok bool
	check(t, p.Call(t.Context(), "daemon.unwatch", map[string]string{"id": "a"}, &ok))
	if !ok {
		t.Fatal("unwatch")
	}
	p.Close()
	p, updates, events = connect()
	await(t, reads) <- 3
	want("3")
	events <- core.Event{Name: "test.write"}
	last := await(t, reads)
	check(t, os.WriteFile(token, []byte("rotated"), 0600))
	last <- 4
	await(t, p.Done())
	if len(updates) != 0 {
		t.Fatal("stale delivery")
	}
}

type terminalStub struct {
	conn net.Conn
	size chan int
}

func (d terminalStub) Attach(ctx context.Context, id string, c, r int) (net.Conn, error) {
	if id != "run" || c != 80 || r != 24 {
		return nil, net.ErrClosed
	}
	return d.conn, nil
}
func (d terminalStub) Resize(ctx context.Context, id string, c, r int) error {
	d.size <- c * r
	return nil
}
func TestTerminal(t *testing.T) {
	s, url, token := serve(t, new(rpckit.Registry), nil)
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	end, _ := ctx.Deadline()
	check(t, b.SetDeadline(end))
	size := make(chan int, 1)
	s.terminal = terminalStub{a, size}
	url += "/terminal?id=run&cols=80&rows=24"
	if c, _, err := websocket.Dial(ctx, url, nil); err == nil {
		c.CloseNow()
		t.Fatal("unauthorized")
	}
	c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: auth})
	check(t, err)
	defer c.CloseNow()
	check(t, c.Write(ctx, websocket.MessageBinary, []byte("x")))
	var input [1]byte
	_, err = b.Read(input[:])
	check(t, err)
	if input[0] != 'x' {
		t.Fatal(input)
	}
	check(t, c.Write(ctx, websocket.MessageText, []byte(`{"cols":100,"rows":25}`)))
	if await(t, size) != 2500 {
		t.Fatal("resize")
	}
	_, err = b.Write([]byte("y"))
	check(t, err)
	typ, msg, err := c.Read(ctx)
	check(t, err)
	if typ != websocket.MessageBinary || string(msg) != "y" {
		t.Fatal(typ, msg)
	}
	check(t, os.Remove(token))
	_, err = b.Write([]byte("z"))
	check(t, err)
	if _, _, err = c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("terminal revocation", err)
	}
}

func TestWatchLimits(t *testing.T) {
	f := feed{subscriptions: make(chan chan core.Event, 20)}
	r := new(rpckit.Registry)
	check(t, rpckit.Register(r, "read", func(context.Context, struct{}) (int, error) { return 1, nil }))
	_, url, _ := serve(t, r, f)
	p, err := rpckit.Dial(t.Context(), url+"/rpc", nil, auth, nil)
	check(t, err)
	defer p.Close()
	watch := func(id string) error {
		return p.Call(t.Context(), "daemon.watch", map[string]string{"method": "read", "id": id}, nil)
	}
	check(t, watch("a"))
	if watch("a") == nil {
		t.Fatal("duplicate id")
	}
	for _, id := range "bcdefghijklmnop" {
		check(t, watch(string(id)))
	}
	if watch("q") == nil {
		t.Fatal("watch limit not enforced")
	}
	check(t, p.Call(t.Context(), "daemon.unwatch", map[string]string{"id": "a"}, nil))
	check(t, watch("q"))
}

func TestTerminalEOF(t *testing.T) {
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	a, b := net.Pipe()
	defer b.Close()
	s.terminal = terminalStub{conn: a}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url+"/terminal?id=run&cols=80&rows=24", &websocket.DialOptions{HTTPHeader: auth})
	check(t, err)
	defer c.CloseNow()
	b.Close()
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatal(err)
	}
}

type gatedWatch struct{ release chan struct{} }

func (g gatedWatch) Watch(ctx context.Context, id, run string, after uint64) (core.ThreadBatch, error) {
	if after == 1 {
		select {
		case <-g.release:
		case <-ctx.Done():
			return core.ThreadBatch{}, ctx.Err()
		}
	}
	return core.ThreadBatch{RunID: "r", Seq: after + 1}, nil
}

func TestThreadRevocation(t *testing.T) {
	s, url, token := serve(t, new(rpckit.Registry), nil)
	release := make(chan struct{})
	s.threads = gatedWatch{release}
	peer, err := rpckit.Dial(t.Context(), url+"/rpc", nil, auth, nil)
	check(t, err)
	defer peer.Close()
	events, stop, err := peer.Subscribe("core.thread.events")
	check(t, err)
	defer stop()
	check(t, peer.Call(t.Context(), "core.thread.watch", core.ThreadCursor{ID: "t"}, nil))
	await(t, events)
	check(t, os.WriteFile(token, []byte("changed"), 0600))
	close(release)
	await(t, peer.Done())
	if len(events) != 0 {
		t.Fatal("delivery after revocation")
	}
}

type failedThreadWatch struct{}

func (failedThreadWatch) Watch(context.Context, string, string, uint64) (core.ThreadBatch, error) {
	return core.ThreadBatch{Gap: true}, net.ErrClosed
}

func TestThreadWatchPermanentFailure(t *testing.T) {
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	s.threads = failedThreadWatch{}
	peer, err := rpckit.Dial(t.Context(), url+"/rpc", nil, auth, nil)
	check(t, err)
	defer peer.Close()
	check(t, peer.Call(t.Context(), "core.thread.watch", core.ThreadCursor{ID: "t", RunID: "r", After: 7}, nil))
	await(t, peer.Done())
}

func TestThreadTerminalRequiresRun(t *testing.T) {
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	s.terminal = terminalStub{}
	c, res, err := websocket.Dial(t.Context(), url+"/terminal?id=thread_a&cols=80&rows=24", &websocket.DialOptions{HTTPHeader: auth})
	if err == nil {
		c.CloseNow()
		t.Fatal("thread attach without run ID")
	}
	if res == nil || res.StatusCode != 400 {
		t.Fatal(err)
	}
}

type threadTerminalStub struct{ terminalStub }

func (d threadTerminalStub) Attach(ctx context.Context, id, run string, cols, rows int) (net.Conn, error) {
	if id != "thread_a" {
		return nil, net.ErrClosed
	}
	return d.terminalStub.Attach(ctx, run, cols, rows)
}
func (d threadTerminalStub) Resize(ctx context.Context, id, run string, cols, rows int) error {
	if id != "thread_a" || run != "run" {
		return net.ErrClosed
	}
	return d.terminalStub.Resize(ctx, run, cols, rows)
}

func TestThreadTerminal(t *testing.T) {
	s, url, _ := serve(t, new(rpckit.Registry), nil)
	a, b := net.Pipe()
	defer b.Close()
	size := make(chan int, 1)
	s.threadTerminal = threadTerminalStub{terminalStub{a, size}}
	base := "http" + strings.TrimPrefix(url, "ws")
	ticket := getTicket(t, http.DefaultClient, base, base, "valid", `{"target":"terminal","id":"thread_a","run_id":"run"}`, 200)
	c := browserDial(t, http.DefaultClient, url+"/terminal?id=thread_a&run_id=run&cols=80&rows=24", base, ticket, "")
	if c == nil {
		t.Fatal("terminal upgrade failed")
	}
	check(t, c.Write(t.Context(), websocket.MessageText, []byte(`{"cols":100,"rows":25}`)))
	if await(t, size) != 2500 {
		t.Fatal("resize")
	}
}
