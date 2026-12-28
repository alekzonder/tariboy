package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type testModules struct{ session *module.Session }

func (h *testModules) Ready(name string) *module.Session {
	if h.session != nil && name == h.session.Manifest.Name {
		return h.session
	}
	return nil
}
func (h *testModules) Active() []*module.Session {
	if h.session == nil {
		return nil
	}
	return []*module.Session{h.session}
}

func toolProvider(t *testing.T, ctx context.Context, reg *rpckit.Registry) *rpckit.Peer {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		p, err := rpckit.Accept(w, q, reg)
		if err != nil {
			t.Error(err)
			return
		}
		<-p.Done()
	}))
	t.Cleanup(srv.Close)
	peer, err := rpckit.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { peer.Close() })
	return peer
}

func TestToolAccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reg rpckit.Registry
	entered := make(chan struct{})
	release := make(chan struct{})
	if err := rpckit.Register(&reg, "text.run", func(ctx context.Context, in struct{ Block bool }) (string, error) {
		if in.Block {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return "ok", nil
	}); err != nil {
		t.Fatal(err)
	}
	peer := toolProvider(t, ctx, &reg)
	h := &testModules{session: &module.Session{Context: ctx, Peer: peer, Manifest: moduleproto.Manifest{Name: "sample", Services: []moduleproto.Service{{Name: "text", Methods: []string{"run"}}}, Tools: []moduleproto.Binding{{Name: "run", Method: "text.run"}}}}}
	var revoked atomic.Bool
	s := Services{host: h, grants: func(context.Context, string) ([]string, error) {
		if revoked.Load() {
			return nil, nil
		}
		return []string{"sample.run"}, nil
	}}
	if list, err := s.Tools(ctx, "alice"); err != nil || len(list) != 1 || list[0] != "sample.run" {
		t.Fatal(list, err)
	}
	if _, err := s.Call(ctx, "sample.text.hidden", nil); err == nil {
		t.Fatal("undeclared method")
	}
	done := make(chan error, 1)
	go func() { _, err := s.Tool(ctx, "alice", "sample.run", json.RawMessage(`{"Block":true}`)); done <- err }()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-entered:
	}
	if got, err := s.Call(ctx, "sample.text.run", nil); err != nil || string(got.(json.RawMessage)) != `"ok"` {
		t.Fatal(got, err)
	}
	revoked.Store(true)
	close(release)
	if err := <-done; err == nil {
		t.Fatal("exposed revoked result")
	}
	if _, err := s.Tool(ctx, "alice", "sample.run", nil); err == nil {
		t.Fatal("allowed revoked tool")
	}
}

func TestModuleAccess(t *testing.T) {
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	session := &module.Session{Context: t.Context(), Manifest: moduleproto.Manifest{Name: "sample", Permissions: moduleproto.Permissions{Methods: []string{"core.agent.list", "core.event.publish"}}, Events: []string{"sent"}}}
	host := &testModules{session: session}
	r.Services.host = host
	reg := r.moduleRegistry(session)
	for _, method := range []string{"core.agent.get", "core.agent.remove", "core.mail.list", "core.image.get"} {
		if err := reg.Call(t.Context(), method, nil, nil); err == nil {
			t.Fatal(method)
		}
	}
	if err := reg.Call(t.Context(), "core.agent.list", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := reg.Call(t.Context(), "core.agent.list", map[string]string{"after": "test"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := reg.Call(t.Context(), "core.event.publish", map[string]string{"name": "core.agent.created"}, nil); err == nil {
		t.Fatal("forged event")
	}
	if err := reg.Call(t.Context(), "core.event.publish", map[string]string{"name": "sent"}, nil); err != nil {
		t.Fatal(err)
	}
	host.session = nil
	if err := reg.Call(t.Context(), "core.agent.list", nil, nil); err == nil {
		t.Fatal("stale session")
	}
}

func TestModuleEventFitsDelivery(t *testing.T) {
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	methods, err := r.moduleMethods(&module.Session{Manifest: moduleproto.Manifest{Name: "sample", Events: []string{"sent"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := methods.Call(t.Context(), "core.event.publish", map[string]string{"name": "sent", "data": strings.Repeat("x", rpckit.MaxMessageSize-65)}, nil); err == nil {
		t.Fatal("published oversized event")
	}
}

type revocableModule struct {
	*testModules
	revoked atomic.Bool
}

func (h *revocableModule) Ready(name string) *module.Session {
	if h.revoked.Load() {
		return nil
	}
	return h.testModules.Ready(name)
}

func TestThreadReadRevokedDuringDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	row, err := r.Threads.Create(ctx, ThreadConfig{Title: "private", Harness: "codex", PermissionMode: "default", CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	const method = "core.thread.get"
	session := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample", Permissions: moduleproto.Permissions{Methods: []string{method}}}}
	host := &revocableModule{testModules: &testModules{session: session}}
	r.Services.host = host
	reg := r.moduleRegistry(session)
	var got publicThread
	if err := reg.Call(ctx, method, ThreadID{row.ID}, &got); err != nil || got.Title != "private" {
		t.Fatal(got, err)
	}

	// Block the authorized read inside the thread store until the launch is revoked.
	db := r.store.DB
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := db.Stats().WaitCount
	got = publicThread{}
	done := make(chan error, 1)
	go func() { done <- reg.Call(ctx, method, ThreadID{row.ID}, &got) }()
	for db.Stats().WaitCount == before {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	host.revoked.Store(true)
	conn.Close()
	err = <-done
	if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32003 || got != (publicThread{}) {
		t.Fatal(err, got)
	}
}

func TestModuleContracts(t *testing.T) {
	ctx := t.Context()
	var reg rpckit.Registry
	var writes atomic.Int32
	if err := rpckit.Register(&reg, "text.write", func(_ context.Context, in moduleproto.Invocation) (string, error) {
		writes.Add(1)
		return in.Caller.Kind, nil
	}); err != nil {
		t.Fatal(err)
	}
	m := moduleproto.Manifest{Name: "sample", CallerContext: true, Services: []moduleproto.Service{{Name: "text", Methods: []string{"write"}}}}
	session := func(version string) *module.Session {
		return &module.Session{Manifest: m, Context: ctx, Peer: toolProvider(t, ctx, &reg), Contract: moduleproto.Contract{Version: version}}
	}
	host := &testModules{session: session("1.0.0")}
	runtime, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	services := runtime.Services
	services.host = host
	host.session.Contract.Methods = []rpckit.Method{{Name: "sample.text.read", Watch: &rpckit.Watch{Events: []string{"sample.updated"}}}}
	host.session.Manifest.Permissions.Methods = []string{"core.event.publish"}
	host.session.Manifest.APIs = &moduleproto.APIDependencies{Optional: map[string]string{"core": "2.0.0"}}
	if _, events, _ := services.WatchContext(ctx, "sample.text.read"); events != nil || services.Contracts()["sample"].Methods[0].Watch != nil {
		t.Error("exposed watch with incompatible private Core dependency")
	}
	host.session.Manifest.APIs.Optional["core"] = PeerAPIVersion
	pinned, events, _ := services.WatchContext(ctx, "sample.text.read")
	if len(events) != 1 || services.Contracts()["sample"].Methods[0].Watch == nil {
		t.Fatal("missing watch")
	}
	version := services.Contracts()["sample"].Version
	client := rpckit.WithAPIVersion(ctx, version)
	for _, actual := range []string{"2.0.0", ""} {
		host.session = session(actual)
		contract, ok := services.Contracts()["sample"]
		if !ok || contract.Version != actual {
			t.Fatal(contract)
		}
		var operator rpckit.Registry
		operator.SetFallback(services.Call)
		httpServer := httptest.NewServer(&operator)
		t.Cleanup(httpServer.Close)
		httpClient := &rpckit.HTTPClient{URL: httpServer.URL}
		wsClient := toolProvider(t, ctx, &operator)
		denied := toolProvider(t, ctx, runtime.moduleRegistry(host.session))
		if err := denied.Call(client, "sample.text.write", nil, nil); err == nil {
			t.Fatal("ungranted private call succeeded")
		} else if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32003 {
			t.Fatal(err)
		}
		host.session.Manifest.Permissions.Methods = []string{"sample.text.write"}
		private := toolProvider(t, ctx, runtime.moduleRegistry(host.session))
		for _, c := range []moduleproto.Client{httpClient, wsClient, private} {
			err := c.Call(client, "sample.text.write", nil, nil)
			if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != rpckit.IncompatibleAPI || writes.Load() != 0 {
				t.Fatal(err, writes.Load())
			}
		}
	}
	if _, err := services.Call(ctx, "sample.text.write", nil); err != nil {
		t.Fatal(err)
	}
	host.session = session("1.1.0")
	if _, err := services.Call(pinned, "sample.text.write", nil); err == nil {
		t.Fatal("retargeted watch")
	}
	if result, err := services.Call(client, "sample.text.write", nil); err != nil || string(result.(json.RawMessage)) != `"operator"` || writes.Load() != 2 {
		t.Fatal(result, err)
	}
	host.session = nil
	if len(services.Contracts()) != 0 {
		t.Fatal("disabled provider still visible")
	}
}

func TestPrivateCoreVersionAfterGrant(t *testing.T) {
	r, err := Open(Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	session := &module.Session{Context: t.Context(), Manifest: moduleproto.Manifest{Name: "sample"}}
	r.Services.host = &testModules{session: session}
	reg := r.moduleRegistry(session)
	ctx := rpckit.WithAPIVersion(t.Context(), "2.0.0")
	const method = "core.agent.list"
	if e, ok := errors.AsType[*rpckit.Error](reg.Call(ctx, method, nil, nil)); !ok || e.Code != -32003 {
		t.Fatalf("ungranted method: %v", e)
	}
	session.Manifest.Permissions.Methods = []string{method}
	if e, ok := errors.AsType[*rpckit.Error](reg.Call(ctx, method, nil, nil)); !ok || e.Code != rpckit.IncompatibleAPI {
		t.Fatalf("incompatible version: %v", e)
	}
	session.Manifest.APIs = &moduleproto.APIDependencies{Optional: map[string]string{"core": "2.0.0"}}
	if err := reg.Call(t.Context(), method, nil, nil); err == nil {
		t.Fatal("missing optional version guard")
	}
	session.Manifest.APIs.Optional["core"] = "1.0.0"
	if err := reg.Call(rpckit.WithAPIVersion(t.Context(), "1.0.0"), method, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProviderStreamSource(t *testing.T) {
	type params struct {
		ID string `json:"id"`
	}
	r := new(rpckit.Registry)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(rpckit.Register(r, "log.read", func(context.Context, params) (bool, error) { t.Error("public call replayed"); return false, nil }))
	check(rpckit.DeclareStream[string](r, "log.read", "persistent"))
	m := moduleproto.Manifest{Name: "sample", Services: []moduleproto.Service{{Name: "log", Methods: []string{"read"}}}}
	contract, err := moduleproto.NewContract(m, "2.0.0", r.Methods())
	check(err)
	check(moduleproto.RegisterStream(r, "log.read", func(ctx context.Context, in moduleproto.StreamRead[params]) (rpckit.Page[string], error) {
		if in.Params.ID != "a" || in.Caller.Kind != "operator" || in.After != 9007199254740993 || in.Generation != "g" || rpckit.APIVersion(ctx) != "" {
			t.Error(in)
		}
		return rpckit.Page[string]{Generation: "g", Seq: in.After + 1, Events: []string{"done"}, Complete: true}, nil
	}))
	p := &module.Session{Context: t.Context(), Manifest: m, Contract: contract, Peer: toolProvider(t, t.Context(), r)}
	h := &testModules{session: p}
	s := Services{host: h}
	mode, source := s.StreamSource("sample.log.read", json.RawMessage(`{"id":"a"}`))
	if mode != "persistent" || source == nil {
		t.Fatal(mode)
	}
	if _, write := s.StreamSource("sample.log.write", nil); write != nil {
		t.Fatal("undeclared stream")
	}
	c := rpckit.Cursor{Generation: "g", After: 9007199254740993}
	if _, err := source(rpckit.WithAPIVersion(t.Context(), "3.0.0"), c); err == nil {
		t.Fatal("accepted incompatible version")
	}
	ctx := rpckit.WithAPIVersion(t.Context(), "2.0.0")
	page, err := source(ctx, c)
	check(err)
	if page.Seq != c.After+1 || !page.Complete || string(page.Events[0]) != `"done"` {
		t.Fatal(page)
	}
	h.session = &module.Session{Context: t.Context(), Manifest: m, Contract: contract}
	if _, err = source(ctx, c); err == nil {
		t.Fatal("read from replacement launch")
	}
}
