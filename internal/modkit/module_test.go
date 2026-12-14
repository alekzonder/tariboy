package modkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

type listResult struct {
	Names []string `json:"names"`
}

type pingResult struct {
	Pong string `json:"pong"`
}

func testModule() *Module {
	return &Module{
		Name: "demo", Version: "1.2.3",
		Manifest: func() modproto.Manifest {
			return modproto.Manifest{Exec: "demo", Permissions: []string{modproto.PermEventsRead},
				API: modproto.API{Groups: []modproto.Group{{Path: "demo", Summary: "Demo"}}}}
		},
		Commands: []Command{
			WithResult[pingResult](Command{
				Command: modproto.Command{Path: "demo.ping", Summary: "Ping",
					HTTP: &modproto.HTTPRoute{Method: "POST", Path: "/demo/ping"}},
				Handler: func(_ context.Context, r Request) (any, error) {
					name, err := r.String("name")
					if err != nil {
						return nil, err
					}
					n, _, err := r.OptInt("n")
					if err != nil {
						return nil, err
					}
					return pingResult{Pong: strings.Repeat(name, max(n, 1)) + "|" + r.Caller + "|" + r.Principal + "|" + r.Agent + "|" + r.Iteration}, nil
				},
			}),
			WithResult[[]listResult](Command{
				Command: modproto.Command{Path: "demo.fail", Summary: "Fail"},
				Handler: func(context.Context, Request) (any, error) {
					return nil, Error{Status: 409, Code: "conflict", Msg: "nope"}
				},
			}),
			{Command: modproto.Command{Path: "demo.boom", Summary: "Boom"},
				Handler: func(context.Context, Request) (any, error) { return nil, errors.New("secret detail") }},
		},
		Routes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /tools/demo/{id}", func(w http.ResponseWriter, r *http.Request) {
				_, _, agent, _ := Identity(r)
				WriteOK(w, map[string]string{"id": r.PathValue("id"), "agent": agent})
			})
		},
		Hooks: map[string]HookFunc{
			modproto.HookModuleStop: func(_ context.Context, body json.RawMessage) (any, error) {
				var req modproto.StopRequest
				if err := json.Unmarshal(body, &req); err != nil {
					return nil, err
				}
				return map[string]string{"stopped": req.Reason}, nil
			},
		},
	}
}

func do(h http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details"`
	} `json:"error"`
}

func decode(t *testing.T, rr *httptest.ResponseRecorder) envelope {
	t.Helper()
	var e envelope
	if err := json.Unmarshal(rr.Body.Bytes(), &e); err != nil {
		t.Fatalf("body %q: %v", rr.Body, err)
	}
	return e
}

func TestCommandDispatchAndIdentity(t *testing.T) {
	t.Parallel()
	h := testModule().Handler()
	rr := do(h, "POST", "/commands/demo.ping", `{"params":{"name":"ab","n":2}}`, map[string]string{
		modproto.HeaderCaller: "operator", modproto.HeaderPrincipal: "user:customer",
		modproto.HeaderAgent: "alice", modproto.HeaderIteration: "it-1"})
	e := decode(t, rr)
	var res pingResult
	_ = json.Unmarshal(e.Result, &res)
	if rr.Code != 200 || !e.OK || res.Pong != "abab|operator|user:customer|alice|it-1" {
		t.Fatalf("answer = %d %s", rr.Code, rr.Body)
	}
}

func TestCommandErrorEnvelopes(t *testing.T) {
	t.Parallel()
	h := testModule().Handler()
	cases := []struct {
		name, path, body string
		status           int
		code             string
	}{
		{"handler error keeps its status", "/commands/demo.fail", `{"params":{}}`, 409, "conflict"},
		{"missing param", "/commands/demo.ping", `{"params":{}}`, 400, "missing_param"},
		{"wrong param type", "/commands/demo.ping", `{"params":{"name":"a","n":"x"}}`, 400, "bad_param"},
		{"unknown error is internal", "/commands/demo.boom", `{}`, 500, "internal"},
		{"bad json", "/commands/demo.ping", `{`, 400, "bad_request"},
		{"unknown command", "/commands/demo.nope", `{}`, 404, "not_found"},
		{"unknown hook", "/hooks/agent.export", `{}`, 404, "not_found"},
	}
	for _, c := range cases {
		rr := do(h, "POST", c.path, c.body, nil)
		e := decode(t, rr)
		if rr.Code != c.status || e.OK || e.Error == nil || e.Error.Code != c.code {
			t.Errorf("%s: %d %s", c.name, rr.Code, rr.Body)
		}
	}
	if rr := do(h, "POST", "/commands/demo.boom", `{}`, nil); strings.Contains(rr.Body.String(), "secret detail") {
		t.Errorf("internal error leaked its message: %s", rr.Body)
	}
}

func TestHookAndRouteDispatch(t *testing.T) {
	t.Parallel()
	h := testModule().Handler()
	rr := do(h, "POST", "/hooks/module.stop", `{"reason":"handoff"}`, nil)
	e := decode(t, rr)
	if rr.Code != 200 || !e.OK || string(e.Result) != `{"stopped":"handoff"}` {
		t.Fatalf("hook = %d %s", rr.Code, rr.Body)
	}
	rr = do(h, "GET", "/tools/demo/7", "", map[string]string{modproto.HeaderAgent: "bob"})
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"agent":"bob"`) || !strings.Contains(rr.Body.String(), `"id":"7"`) {
		t.Fatalf("route = %d %s", rr.Code, rr.Body)
	}
	if rr := do(h, "GET", "/health", "", nil); rr.Code != 200 {
		t.Fatalf("health = %d", rr.Code)
	}
}

func TestManifestIsDerivedFromCommandsAndHooks(t *testing.T) {
	t.Parallel()
	mf := testModule().FullManifest()
	if mf.Name != "demo" || mf.Version != "1.2.3" || mf.ProtocolVersion != modproto.ProtocolV2 || mf.Exec != "demo" {
		t.Fatalf("manifest = %+v", mf)
	}
	if len(mf.API.Commands) != 3 || mf.API.Commands[0].Path != "demo.ping" {
		t.Fatalf("commands = %+v", mf.API.Commands)
	}
	ping := mf.API.Commands[0]
	if ping.ResultSchema["$ref"] != "#/components/schemas/pingResult" || ping.Schemas["pingResult"] == nil {
		t.Fatalf("ping result schema = %v %v", ping.ResultSchema, ping.Schemas)
	}
	if mf.API.Commands[1].ResultSchema["type"] != "array" {
		t.Fatalf("list result schema = %v", mf.API.Commands[1].ResultSchema)
	}
	if len(mf.API.Groups) != 1 || len(mf.Hooks) != 1 || mf.Hooks[0] != modproto.HookModuleStop {
		t.Fatalf("groups/hooks = %+v %v", mf.API.Groups, mf.Hooks)
	}
	raw, _ := json.Marshal(mf)
	for _, want := range []string{`"capabilities":[]`, `"events":[]`, `"raw_routes":[]`, `"agent_routes":[]`} {
		if !bytes.Contains(raw, []byte(want)) {
			t.Errorf("manifest JSON lacks %s: %s", want, raw)
		}
	}
}

func TestManifestServicesSorted(t *testing.T) {
	t.Parallel()
	newService := func(name string) Service {
		return ServiceOf(name, "Service "+name, func(_ context.Context, req serviceRequest) (serviceResponse, error) {
			return serviceResponse{Text: req.Text}, nil
		})
	}
	m := &Module{Services: []Service{newService("zeta.last"), newService("alpha.first")}}
	want := []modproto.ServiceRoute{m.Services[1].ServiceRoute, m.Services[0].ServiceRoute}
	if got := m.FullManifest().API.ServiceRoutes; !reflect.DeepEqual(got, want) {
		t.Fatalf("service routes = %+v, want sorted declarations %+v", got, want)
	}
}

func TestManifestOmitsEmptyServices(t *testing.T) {
	t.Parallel()
	for _, empty := range []*Module{{}, {Services: []Service{}}} {
		raw, err := json.Marshal(empty.FullManifest())
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("service_routes")) {
			t.Fatalf("empty services are present in manifest %s", raw)
		}
	}
}

func TestMainManifestArgumentPrintsManifest(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := realMain([]string{"manifest"}, &out, &errOut, testModule(), nil); code != 0 {
		t.Fatalf("code = %d %s", code, errOut.String())
	}
	var mf modproto.Manifest
	if err := json.Unmarshal(out.Bytes(), &mf); err != nil || mf.Name != "demo" || len(mf.API.Commands) != 3 {
		t.Fatalf("manifest output %q: %v", out.String(), err)
	}
}

// running is a module started with run.
type running struct {
	cfg    ServeConfig
	cancel context.CancelFunc
	done   chan error
}

func startRun(t *testing.T, workdir string, start func(context.Context, Env) error) (*running, plugins.Handshake) {
	t.Helper()
	pr, pw := io.Pipe()
	cfg := ServeConfig{Name: "demo", Socket: filepath.Join(testutil.ShortDir(t), "m.sock"), Workdir: workdir,
		DaemonSocket: "/nonexistent", Token: "tok", Handshake: pw}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := &running{cfg: cfg, cancel: cancel, done: make(chan error, 1)}
	go func() {
		err := Serve(ctx, testModule(), start, cfg)
		pw.Close()
		r.done <- err
	}()
	hs, err := plugins.ReadHandshake(pr)
	if err != nil {
		t.Fatalf("handshake: %v (run: %v)", err, <-r.done)
	}
	return r, hs
}

func TestRunServesAndPrintsHandshake(t *testing.T) {
	t.Parallel()
	started := make(chan Env, 1)
	r, hs := startRun(t, t.TempDir(), func(ctx context.Context, env Env) error {
		started <- env
		<-ctx.Done()
		return nil
	})
	if hs.Name != "demo" || hs.Version != "1.2.3" || hs.ProtocolVersion != 2 || hs.Socket != r.cfg.Socket || len(hs.Types) != 0 {
		t.Fatalf("handshake = %+v", hs)
	}
	if err := (plugins.Handshake{Name: "demo", ProtocolVersion: 2}).Validate(plugins.Manifest{Name: "demo", ProtocolVersion: 2}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(r.cfg.Socket); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket = %v %v", fi, err)
	}
	if err := plugins.NewClient(r.cfg.Socket).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := plugins.NewClient(r.cfg.Socket).Hook(context.Background(), "module.stop", modproto.StopRequest{Reason: "stop"}, &out); err != nil || out["stopped"] != "stop" {
		t.Fatalf("hook = %v %v", out, err)
	}
	if env := <-started; env.Workdir != r.cfg.Workdir || env.Core == nil {
		t.Fatalf("env = %+v", env)
	}
	r.cancel()
	if err := <-r.done; err != nil {
		t.Fatalf("run = %v", err)
	}
	if _, err := net.Dial("unix", r.cfg.Socket); err == nil {
		t.Fatal("socket still accepts after Run returned")
	}
}

func TestRunSecondInstanceIsLocked(t *testing.T) {
	t.Parallel()
	workdir := t.TempDir()
	first, _ := startRun(t, workdir, nil)
	var printed bytes.Buffer
	cfg := first.cfg
	cfg.Socket = filepath.Join(testutil.ShortDir(t), "second.sock")
	cfg.Handshake = &printed
	err := Serve(context.Background(), testModule(), nil, cfg)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second run = %v, want ErrLocked", err)
	}
	if printed.Len() != 0 {
		t.Fatalf("second instance printed %q", printed.String())
	}
	if _, err := os.Stat(cfg.Socket); err == nil {
		t.Fatal("second instance created its socket")
	}
	if err := plugins.NewClient(first.cfg.Socket).Health(context.Background()); err != nil {
		t.Fatalf("first instance disturbed: %v", err)
	}
	first.cancel()
	<-first.done
	// The lock is released with the process-level run, so a new run starts.
	again, _ := startRun(t, workdir, nil)
	again.cancel()
	if err := <-again.done; err != nil {
		t.Fatal(err)
	}
}

func TestRunStartErrorShutsDownAndIsReturned(t *testing.T) {
	t.Parallel()
	boom := errors.New("start failed")
	r, _ := startRun(t, t.TempDir(), func(context.Context, Env) error { return boom })
	select {
	case err := <-r.done:
		if !errors.Is(err, boom) {
			t.Fatalf("run = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after start failed")
	}
}

func TestRunReplacesStaleSocket(t *testing.T) {
	t.Parallel()
	dir := testutil.ShortDir(t)
	sock := filepath.Join(dir, "m.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	cfg := ServeConfig{Name: "demo", Socket: sock, Workdir: t.TempDir(), Handshake: pw}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, testModule(), nil, cfg) }()
	if _, err := plugins.ReadHandshake(pr); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestServeWithoutHandshakeCallsOnListening(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(testutil.ShortDir(t), "m.sock")
	var listening atomic.Int32
	cfg := ServeConfig{Name: "demo", Socket: sock, Workdir: t.TempDir(),
		OnListening: func() { listening.Add(1) }}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	startedAfterListening := make(chan bool, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, testModule(), func(ctx context.Context, _ Env) error {
			startedAfterListening <- listening.Load() == 1
			<-ctx.Done()
			return nil
		}, cfg)
	}()
	if !testutil.WaitFor(5*time.Second, func() bool { return len(startedAfterListening) > 0 }) {
		t.Fatal("start never ran")
	}
	if !<-startedAfterListening {
		t.Fatal("start ran before OnListening")
	}
	if err := plugins.NewClient(sock).Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve = %v", err)
	}
	if n := listening.Load(); n != 1 {
		t.Fatalf("OnListening called %d times", n)
	}
}

func TestRunRequiresEnvironment(t *testing.T) {
	t.Parallel()
	if err := Serve(context.Background(), testModule(), nil, ServeConfig{Handshake: io.Discard}); err == nil {
		t.Fatal("run without socket and workdir succeeded")
	}
}
