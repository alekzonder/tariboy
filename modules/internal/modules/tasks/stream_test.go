package tasksmodule

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"github.com/coder/websocket"
)

// serveStream serves the module handler on a real HTTP server, as the
// WebSocket upgrade needs a connection, and returns the stream URL.
func serveStream(t *testing.T, cfg Config) string {
	t.Helper()
	srv := httptest.NewServer(New(cfg).Handler())
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + streamRoute
}

// dialStream opens the stream with the identity headers the gateway sets on
// an operator raw route.
func dialStream(t *testing.T, url string, principal string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{
		modproto.HeaderCaller:    {"operator"},
		modproto.HeaderPrincipal: {principal},
		// A browser page of the daemon: the gateway passes its Origin, which
		// is not the module's host.
		"Origin": {"http://127.0.0.1:9990"},
	}})
	if err != nil {
		t.Fatalf("dial %s: %v (%v)", url, err, resp)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

// readFrame reads one text frame.
func readFrame(t *testing.T, ws *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	typ, raw, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("frame type = %v", typ)
	}
	return raw
}

func readHint(t *testing.T, ws *websocket.Conn) tasks.EventHint {
	t.Helper()
	var hint tasks.EventHint
	if err := json.Unmarshal(readFrame(t, ws), &hint); err != nil {
		t.Fatal(err)
	}
	return hint
}

func TestStreamReplaysFromAfterAndFollows(t *testing.T) {
	t.Parallel()
	svc := newService(t)
	hub := tasks.NewHub(svc)
	svc.SetHub(hub)
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "WS", Name: "Stream"}); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"one", "two"} {
		if _, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "WS", Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	events, err := svc.ListEvents(ctx, customer, "", 0, 1000)
	if err != nil || len(events) < 2 {
		t.Fatalf("events = %v, %v", events, err)
	}
	after := events[0].Sequence

	ws := dialStream(t, serveStream(t, Config{Version: "0.200.0", Control: svc, Events: hub})+
		"?after="+strconv.FormatInt(after, 10), "user:customer")
	for _, want := range events[1:] {
		hint := readHint(t, ws)
		if hint.Type != "event" || hint.Sequence != want.Sequence || hint.Kind != want.Kind || hint.TaskKey != want.TaskKey {
			t.Fatalf("hint = %+v, want event %+v", hint, want)
		}
	}

	task, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "WS", Title: "three"})
	if err != nil {
		t.Fatal(err)
	}
	for {
		hint := readHint(t, ws)
		if hint.Sequence <= events[len(events)-1].Sequence {
			t.Fatalf("replayed again: %+v", hint)
		}
		if hint.TaskKey == task.Key {
			break
		}
	}
}

// fakeSource is an event source whose Replay answers from a function.
type fakeSource struct {
	mu       sync.Mutex
	replay   func(after int64, limit int) ([]tasks.EventHint, bool)
	actors   []tasks.Actor
	wake     chan struct{}
	canceled bool
}

func newFakeSource(replay func(after int64, limit int) ([]tasks.EventHint, bool)) *fakeSource {
	return &fakeSource{replay: replay, wake: make(chan struct{}, 1)}
}

func (f *fakeSource) Replay(_ context.Context, actor tasks.Actor, after int64, limit int) ([]tasks.EventHint, bool, error) {
	f.mu.Lock()
	f.actors = append(f.actors, actor)
	f.mu.Unlock()
	hints, reset := f.replay(after, limit)
	return hints, reset, nil
}

func (f *fakeSource) Subscribe() (<-chan struct{}, func()) {
	return f.wake, func() {
		f.mu.Lock()
		f.canceled = true
		f.mu.Unlock()
	}
}

func (f *fakeSource) isCanceled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canceled
}

func TestStreamReplaysInPagesOf200(t *testing.T) {
	t.Parallel()
	src := newFakeSource(func(after int64, limit int) ([]tasks.EventHint, bool) {
		if limit != 200 {
			t.Errorf("limit = %d", limit)
		}
		var out []tasks.EventHint
		for seq := after + 1; seq <= 201 && len(out) < limit; seq++ {
			out = append(out, tasks.EventHint{Type: "event", Sequence: seq})
		}
		return out, false
	})
	ws := dialStream(t, serveStream(t, Config{Version: "0.200.0", Events: src}), "user:customer")
	for seq := int64(1); seq <= 201; seq++ {
		if got := string(readFrame(t, ws)); got != `{"type":"event","sequence":`+strconv.FormatInt(seq, 10)+`}` {
			t.Fatalf("frame %d = %s", seq, got)
		}
	}
	// The actor is the customer of the principal header.
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.actors) != 2 || src.actors[0] != tasks.CustomerActor("customer") {
		t.Fatalf("replay actors = %+v", src.actors)
	}
}

func TestStreamSendsResetWhenTheCursorIsAhead(t *testing.T) {
	t.Parallel()
	src := newFakeSource(func(after int64, _ int) ([]tasks.EventHint, bool) {
		if after == 7 {
			return []tasks.EventHint{{Type: "event", Sequence: 42, Kind: "task.created", TaskKey: "WS-1", Queue: "WS", TaskRevision: 1}}, true
		}
		return nil, false
	})
	ws := dialStream(t, serveStream(t, Config{Version: "0.200.0", Events: src})+"?after=7", "user:customer")
	if got := string(readFrame(t, ws)); got != `{"type":"reset","sequence":7}` {
		t.Fatalf("first frame = %s", got)
	}
	if got := string(readFrame(t, ws)); got != `{"type":"event","sequence":42,"kind":"task.created","task_key":"WS-1","queue":"WS","task_revision":1}` {
		t.Fatalf("second frame = %s", got)
	}
}

func TestStreamEndsWhenTheClientCloses(t *testing.T) {
	t.Parallel()
	src := newFakeSource(func(int64, int) ([]tasks.EventHint, bool) { return nil, false })
	ws := dialStream(t, serveStream(t, Config{Version: "0.200.0", Events: src}), "user:customer")
	_ = ws.Close(websocket.StatusNormalClosure, "")
	if !testutil.WaitFor(5*time.Second, src.isCanceled) {
		t.Fatal("the subscription outlived the connection")
	}
}

func TestStreamEndsWhenTheSubscriptionCloses(t *testing.T) {
	t.Parallel()
	src := newFakeSource(func(int64, int) ([]tasks.EventHint, bool) { return nil, false })
	ws := dialStream(t, serveStream(t, Config{Version: "0.200.0", Events: src}), "user:customer")
	close(src.wake)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("read after the source closed: %v", err)
	}
}

func TestStreamIsUnavailableWithoutAnEventSource(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, streamRoute, nil)
	req.Header.Set(modproto.HeaderPrincipal, "user:customer")
	New(Config{Version: "0.200.0", Control: newService(t)}).Handler().ServeHTTP(rec, req)
	want := `{"error":{"code":"module_unavailable","message":"module tasks is unavailable"},"ok":false}` + "\n"
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != want {
		t.Fatalf("no events: %d %s", rec.Code, rec.Body)
	}
}

func TestStreamRefusesAPrincipalThatIsNotTheCustomer(t *testing.T) {
	t.Parallel()
	src := newFakeSource(func(int64, int) ([]tasks.EventHint, bool) { return nil, false })
	h := New(Config{Version: "0.200.0", Events: src}).Handler()
	for _, principal := range []string{"", "user:", "agent:alice", "operator"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, streamRoute, nil)
		req.Header.Set(modproto.HeaderPrincipal, principal)
		h.ServeHTTP(rec, req)
		want := `{"error":{"code":"forbidden","message":"unknown principal"},"ok":false}` + "\n"
		if rec.Code != http.StatusForbidden || rec.Body.String() != want {
			t.Errorf("principal %q: %d %s", principal, rec.Code, rec.Body)
		}
	}
}

// The module declares the stream, the task tool route and the Goal selection
// route, with the capabilities tasks and goal and the permission
// iteration.focus the Goal selection needs.
func TestManifestDeclaresTheStreamAndTheAgentRoute(t *testing.T) {
	t.Parallel()
	m := ProcessManifest("0.200.0")
	api := m.API
	raw, _ := json.Marshal(map[string]any{"raw_routes": api.RawRoutes, "agent_routes": api.AgentRoutes})
	want := `{"agent_routes":[{"method":"POST","path":"/tools/tasks/{action}","capability":"tasks"},` +
		`{"method":"POST","path":"/tools/goal/set","capability":"goal"}],` +
		`"raw_routes":[{"method":"GET","path":"/api/tasks/ws","stream":true},` +
		`{"method":"GET","path":"/api/workflow-images/{name}/{tag}/export"},` +
		`{"method":"POST","path":"/api/workflow-image-imports"}]}`
	if string(raw) != want {
		t.Fatalf("routes = %s", raw)
	}
	if !slices.Equal(m.Capabilities, []string{"tasks", "goal"}) || !slices.Contains(m.Permissions, modproto.PermIterationFocus) {
		t.Fatalf("capabilities %v, permissions %v", m.Capabilities, m.Permissions)
	}
	// The parsed manifest passes the daemon's checks with the routes.
	parsedManifest(t)
}
