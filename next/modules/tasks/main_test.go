package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
)

func TestServeRequiresPrivateDataDir(t *testing.T) {
	if os.Getenv("TASKS_TEST_MAIN") == "1" {
		main()
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestServeRequiresPrivateDataDir$")
	cmd.Env = append(os.Environ(), "TASKS_TEST_MAIN=1", "TARIBOY_MODULE_DATA_DIR=relative", moduleproto.SocketEnv+"=")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "private module data") {
		t.Fatalf("tasks: %q, %v", out, err)
	}
}

func TestPrivateError(t *testing.T) {
	e := publicError("create", errors.New("private database path"))
	if strings.Contains(e.Message+string(e.Data), "private") || !strings.Contains(string(e.Data), "tasks.internal_error") {
		t.Fatal(e, string(e.Data))
	}
}

func TestTasksProvider(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("/tmp", "tasks-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("TARIBOY_MODULE_DATA_DIR", dir)
	t.Setenv(moduleproto.SocketEnv, filepath.Join(dir, "host"))
	t.Setenv(moduleproto.TokenEnv, "test")
	ln, err := net.Listen("unix", os.Getenv(moduleproto.SocketEnv))
	if err != nil {
		t.Fatal(err)
	}

	var reg rpckit.Registry
	snap := moduleproto.AgentSnapshot{Name: "bob", Instance: "agent1", Active: true, LatestID: "iteration1"}
	if err := rpckit.Register(&reg, "core.agent.snapshot", func(_ context.Context, p map[string]string) (moduleproto.AgentSnapshot, error) {
		if p["name"] != snap.Name {
			return moduleproto.AgentSnapshot{}, &rpckit.Error{Code: moduleproto.MailboxUnavailable, Message: "absent"}
		}
		return snap, nil
	}); err != nil {
		t.Fatal(err)
	}
	type published struct {
		Name string
		Data map[string]any
	}
	events := make(chan published, 8)
	changed := make(chan struct{}, 1)
	if err := rpckit.Register(&reg, "core.event.publish", func(ctx context.Context, event published) (bool, error) {
		if event.Name == "changed" {
			if len(event.Data) != 0 {
				t.Error("unexpected invalidation payload", event.Data)
			}
			select {
			case changed <- struct{}{}:
			default:
			}
			return true, nil
		}
		select {
		case events <- event:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}); err != nil {
		t.Fatal(err)
	}
	connected := make(chan *rpckit.Peer, 1)
	host := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !moduleproto.HandshakeFromRequest(r).Contract {
			t.Error("contract support not advertised")
		}
		if err := moduleproto.HandshakeFromRequest(r).Validate(manifest, "test"); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		peer, err := rpckit.Accept(w, r, &reg)
		if err != nil {
			t.Error(err)
			return
		}
		connected <- peer
		<-peer.Done()
	})}
	go host.Serve(ln)
	defer host.Close()
	done := make(chan error, 1)
	go func() { done <- serve() }()
	var peer *rpckit.Peer
	select {
	case peer = <-connected:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		peer.Close()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "connection closed") {
				t.Errorf("disconnect: %v", err)
			}
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
	}()
	var raw json.RawMessage
	if err := peer.Call(ctx, moduleproto.ContractMethod, nil, &raw); err != nil {
		t.Fatal(err)
	}
	offline, err := new(server).registerServices(new(rpckit.Registry))
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(offline)
	if err != nil || string(expected) != string(raw) {
		t.Fatal("private and offline contracts differ", err)
	}
	op := moduleproto.Caller{Kind: "operator", Name: "local"}
	bob := moduleproto.Caller{Kind: "agent", Name: snap.Name, Instance: snap.Instance, Iteration: snap.LatestID}
	call := func(caller moduleproto.Caller, action, params string, out any) error {
		return peer.Call(ctx, "items."+action, moduleproto.Invocation{Caller: caller, Params: json.RawMessage(params)}, out)
	}
	revision := func() string {
		t.Helper()
		var out struct{ Revision string }
		if err := call(op, "revision", "{}", &out); err != nil || out.Revision == "" {
			t.Fatal(out, err)
		}
		return out.Revision
	}
	initial := revision()
	var queue store.Queue
	if err := call(op, "queue-create", `{"queue":"DEV"}`, &queue); err != nil || queue.Prefix != "DEV" {
		t.Fatal(queue, err)
	}
	queued := revision()
	if queued == initial {
		t.Fatal("queue creation did not invalidate")
	}
	select {
	case <-changed:
	case <-ctx.Done():
		t.Fatal("missing invalidation")
	}
	var queues []store.Queue
	if err := call(op, "queues", `{"limit":1}`, &queues); err != nil || len(queues) != 1 || queues[0].Prefix != queue.Prefix {
		t.Fatal(queues, err)
	}
	for _, tc := range []struct{ action, params, code, hint string }{
		{"create", `{"queue":"DEV-2","title":"private","assignee":"missing"}`, "tasks.invalid_input", "--parent DEV-2"},
		{"create", `{"queue":"OPS","title":"private"}`, "tasks.not_found", "queues"},
		{"create", `{"queue":"DEV","title":"private","parent":"DEV-3"}`, "tasks.not_found", "show"},
		{"create", `{"queue":"DEV","title":"private","assignee":"missing"}`, "tasks.unknown_agent", "agent list"},
		{"queue-create", `{"queue":"DEV"}`, "tasks.conflict", "queues"},
		{"queue-mode", `{"queue":"DEV","reply_mode":"private"}`, "tasks.invalid_input", "queue-mode"},
		{"dismiss", `{"key":"DEV-1","waiting_for":"bob"}`, "tasks.invalid_input", "dismiss"},
		{"show", `{"key":"DEV-1"}`, "tasks.not_found", "list"},
	} {
		err := call(op, tc.action, tc.params, nil)
		e, ok := errors.AsType[*rpckit.Error](err)
		var data struct {
			Error struct{ Code, Message, Hint string }
		}
		if !ok || json.Unmarshal(e.Data, &data) != nil || data.Error.Code != tc.code ||
			!strings.Contains(data.Error.Hint, tc.hint) || data.Error.Message == "" || strings.Contains(string(e.Data), "private") {
			t.Errorf("%s %s: %v, diagnostic %+v", tc.action, tc.params, err, data)
		}
	}
	if revision() != queued {
		t.Fatal("reads or rejected writes invalidated")
	}
	var task store.Task
	if err := call(op, "create", `{"queue":"DEV","title":"private","assignee":"bob"}`, &task); err != nil || task.Key != "DEV-1" {
		t.Fatal(task, err)
	}
	select {
	case event := <-events:
		if event.Name != "created" || event.Data["key"] != task.Key || event.Data["id"] == nil || event.Data["version"] != float64(task.Version) || len(event.Data) != 3 {
			t.Fatalf("unexpected public event: %+v", event)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := call(op, "queue-create", `{"queue":"OPS"}`, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(op, "move", `{"key":"DEV-1","queue":"OPS","parent":"","version":1}`, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.Name != "updated" || event.Data["key"] != "DEV-1" || event.Data["version"] != float64(2) {
			t.Fatal(event)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for params, want := range map[string]int{`{"queue":"DEV"}`: 0, `{"queue":"OPS"}`: 1, `{}`: 1} {
		var rows []store.Task
		if err := call(op, "list", params, &rows); err != nil || len(rows) != want || want > 0 && rows[0].Queue != "OPS" {
			t.Fatal(params, rows, err)
		}
	}
	if err := peer.Call(ctx, moduleproto.EventMethod, moduleproto.Event{}, nil); err == nil {
		t.Fatal("acknowledged event without an ID")
	}
	if err := moduleproto.Deliver(ctx, peer, moduleproto.Event{ID: "reset1", Reset: true}); err != nil {
		t.Fatal(err)
	}
	var shown store.Task
	if err := call(bob, "show", `{"key":"DEV-1"}`, &shown); err != nil || shown.Title != "private" || shown.Queue != "OPS" {
		t.Fatal(shown, err)
	}
	var view goalView
	if err := call(bob, "goal", "{}", &view); err != nil || view.Agent != bob.Name || view.Key != task.Key {
		t.Fatal(view, err)
	}
	before := revision()
	if err := call(op, "pin", `{"agent":"bob","key":"DEV-1"}`, nil); err != nil || before == revision() {
		t.Fatal("pin", err)
	}
	before = revision()
	if err := call(op, "goal", `{"agent":"bob"}`, nil); err != nil || before != revision() {
		t.Fatal("goal read", err)
	}
	if err := call(op, "create", `{"queue":"OPS","title":"other","priority":"P3"}`, nil); err != nil {
		t.Fatal(err)
	}
	for _, write := range []struct{ action, params string }{
		{"update", `{"key":"OPS-1","title":"edited","version":1}`},
		{"comment", `{"key":"OPS-1","text":"hello"}`},
	} {
		before = revision()
		if err := call(op, write.action, write.params, nil); err != nil || before == revision() {
			t.Fatal(write.action, err)
		}
		var rows []store.Task
		if err := call(op, "list", `{"limit":1}`, &rows); err != nil || len(rows) != 1 || rows[0].Key != task.Key {
			t.Fatal(rows, err)
		}
	}
	if err := call(op, "queue-mode", `{"queue":"OPS","reply_mode":"automatic"}`, &queue); err != nil || queue.ReplyMode != "automatic" {
		t.Fatal(queue, err)
	}
	if err := call(bob, "comment", `{"key":"DEV-1","text":"@customer"}`, nil); err != nil {
		t.Fatal(err)
	}
	var paused []store.Task
	if err := call(op, "list", `{"status":"waiting","waiting_for":"customer"}`, &paused); err != nil || len(paused) != 1 || paused[0].Key != "DEV-1" || paused[0].Version != 3 {
		t.Fatal(paused, err)
	}
	if err := call(op, "dismiss", `{"key":"DEV-1","waiting_for":"customer","version":2}`, nil); err == nil || err.Error() != "Task version conflict." {
		t.Fatal("stale dismissal", err)
	}
	before = revision()
	if err := call(op, "dismiss", `{"key":"DEV-1","waiting_for":"customer","version":3}`, &shown); err != nil || before == revision() || shown.Status != "open" || shown.WaitingFor == nil || len(shown.WaitingFor) != 0 {
		t.Fatal(shown, err)
	}
	stale := bob
	stale.Iteration = "old"
	for _, tc := range []struct {
		who            moduleproto.Caller
		action, params string
		want           error
	}{
		{bob, "revision", "{}", store.ErrForbidden},
		{bob, "queue-mode", `{"queue":"OPS","reply_mode":"manual"}`, store.ErrForbidden},
		{moduleproto.Caller{Kind: "module", Name: "relay"}, "revision", "{}", store.ErrForbidden},
		{stale, "goal", "{}", store.ErrForbidden},
		{bob, "goal", `{"agent":"alice"}`, store.ErrForbidden},
		{bob, "reset", `{"agent":"bob"}`, store.ErrForbidden},
		{op, "goal", `{"agent":"alice"}`, store.ErrUnknownAgent},
		{moduleproto.Caller{}, "list", "{}", store.ErrForbidden},
		{moduleproto.Caller{Kind: "module", Name: "relay"}, "queues", "{}", store.ErrForbidden},
	} {
		err := call(tc.who, tc.action, tc.params, nil)
		if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32010 || e.Message != tc.want.Error() {
			t.Errorf("%s %s: %v, want %v", tc.action, tc.params, err, tc.want)
		}
	}
}

type revisionPublisher struct {
	moduleproto.Client
	server *server
	calls  int
}

func (p *revisionPublisher) Call(_ context.Context, method string, params, out any) error {
	p.calls++
	switch p.calls {
	case 1:
		return errors.New("publication failed")
	case 2:
		p.server.mu.Lock()
		p.server.invalidate()
		p.server.mu.Unlock()
	}
	return nil
}

func TestRevisionRetryCoalescesWithoutLosingConcurrentWrites(t *testing.T) {
	s := new(server)
	p := &revisionPublisher{server: s}
	s.invalidate()
	s.invalidate()
	if err := s.publishRevision(t.Context(), p); err == nil {
		t.Fatal("expected publish error")
	}
	for range 3 {
		if err := s.publishRevision(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	if p.calls != 3 {
		t.Fatalf("got %d calls, want failed publication, retry and concurrent change", p.calls)
	}
}
