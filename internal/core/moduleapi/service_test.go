package moduleapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modevents"
	modulehost "github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	moduleCallPath   = modproto.APIPrefix + "modules/tasks/services/metrics.snapshot"
	imagesPath       = modproto.APIPrefix + "iterations/images"
	latestImagesPath = modproto.APIPrefix + "images/latest"
	usagePath        = modproto.APIPrefix + "ai/usage/by-iteration"
)

func readHost(t *testing.T, reg *modulehost.TokenRegistry, runner modulehost.Runner) *modulehost.Host {
	t.Helper()
	host := modulehost.NewHost(modulehost.HostConfig{
		Tokens: reg, Store: modulehost.NewStore(storetest.Open(t), nil), Runner: runner,
		ModulesDir: testutil.ShortDir(t), EmbeddedSocketDir: testutil.ShortDir(t),
	})
	t.Cleanup(host.StopAll)
	return host
}

func readToken(t *testing.T, reg *modulehost.TokenRegistry, grants ...string) string {
	t.Helper()
	host := readHost(t, reg, nil)
	env, err := host.AddEmbedded(modulehost.Manifest{Name: "reports", ProtocolVersion: 2, Version: "1", Permissions: grants})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.StopEmbedded("reports") })
	return env.Token
}

type revokingBody struct {
	io.Reader
	revoke func()
}

func (b revokingBody) Read(buf []byte) (int, error) {
	b.revoke()
	return b.Reader.Read(buf)
}

func TestModuleCallAndProjectionGuard(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	images := &latestImageReader{}
	a := New(Config{Tokens: reg, Log: quiet(), Reader: storetest.Open(t).Reader(),
		LatestImages: images,
		CallModuleService: func(context.Context, string, string, string, any, any) error {
			t.Error("unexpected service dispatch")
			return nil
		},
	})
	missing := readToken(t, reg)
	wrong := readToken(t, reg, "modules.call:other")
	for _, tc := range []struct {
		path, grant, body string
		limit             int
	}{
		{moduleCallPath, "modules.call:tasks", "{}", 16 << 20},
		{imagesPath, "iterations.images", `{"ids":["one"]}`, 1 << 20},
		{latestImagesPath, "images.latest", `{"names":["one"]}`, 1 << 20},
		{usagePath, "ai.usage", `{"task_keys":["X"]}`, 16 << 20},
	} {
		t.Run(tc.grant, func(t *testing.T) {
			id := modulehost.Identity{Name: "reports", Protocol: 1, Bundled: true, Permissions: []string{tc.grant}}
			legacy, _ := reg.Mint(id)
			id.Protocol = 2
			disk, _ := reg.Mint(id)
			tok := readToken(t, reg, tc.grant)
			for _, check := range []struct {
				token string
				want  int
			}{{"invalid", 401}, {missing, 403}, {wrong, 403}, {legacy, 403}, {disk, 403}} {
				rr := call(a, "POST", tc.path, check.token, tc.body)
				if rr.Code != check.want {
					t.Errorf("got %d %s, want %d", rr.Code, rr.Body, check.want)
				}
			}
			empty := New(Config{Tokens: reg})
			if rr := call(empty, "POST", tc.path, tok, tc.body); rr.Code != 503 || errCode(t, rr) != "unavailable" {
				t.Errorf("missing dependency: got %d %s", rr.Code, rr.Body)
			}
			for _, bad := range []string{"", "null", "[]", "{", tc.body + " {}", tc.body + "\xff"} {
				if rr := call(a, "POST", tc.path, tok, bad); rr.Code != 400 {
					t.Errorf("invalid body %q: got %d %s", bad, rr.Code, rr.Body)
				}
			}
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body+strings.Repeat(" ", tc.limit)))
			req.ContentLength = -1
			req.Header.Set("X-Module-Token", tok)
			rr := httptest.NewRecorder()
			a.ServeHTTP(rr, req)
			if rr.Code != 413 || errCode(t, rr) != "too_large" {
				t.Errorf("oversize: got %d %s", rr.Code, rr.Body)
			}
			req = httptest.NewRequest("POST", tc.path, revokingBody{strings.NewReader(tc.body), func() { reg.Revoke(tok) }})
			req.Header.Set("X-Module-Token", tok)
			rr = httptest.NewRecorder()
			a.ServeHTTP(rr, req)
			if rr.Code != 401 || call(a, "POST", tc.path, tok, tc.body).Code != 401 {
				t.Errorf("revoked while reading: got %d %s, want 401", rr.Code, rr.Body)
			}
		})
	}
	if images.calls != 0 {
		t.Errorf("unexpected image reads: %d", images.calls)
	}
}

func TestModuleCalls(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := readToken(t, reg, "modules.call:tasks")
	a := New(Config{Tokens: reg, Log: quiet()})
	const body = `{"n":9007199254740993}`
	calls := 0
	w := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
	a.cfg.CallModuleService = func(ctx context.Context, caller, module, name string, in, out any) error {
		calls++
		wire, err := json.Marshal(in)
		if caller != "reports" || module != "tasks" || name != "metrics.snapshot" || err != nil || string(wire) != body {
			t.Errorf("dispatch %q %q %q %s: %v", caller, module, name, wire, err)
		}
		if !w.read.IsZero() || !w.write.IsZero() || ctx.Err() != nil {
			t.Error("upload deadline or cancellation carried into dispatch")
		}
		return json.Unmarshal(wire, out)
	}
	req := httptest.NewRequest("POST", moduleCallPath, strings.NewReader(body+strings.Repeat(" ", 1<<20)))
	req.Header.Set("X-Module-Token", tok)
	req.Header.Set("X-Tariboy-Caller", "core")
	a.ServeHTTP(w, req)
	if w.write.IsZero() {
		t.Error("missing response deadline")
	}
	var got json.RawMessage
	if w.Code != 200 || modproto.DecodeServiceResult(w.Body.Bytes(), &got) != nil || string(got) != body {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	for _, target := range []string{"other", "reports", "*", "tasks%2Fmore"} {
		if rr := call(a, "POST", strings.Replace(moduleCallPath, "tasks", target, 1), tok, body); rr.Code != 403 {
			t.Errorf("target %s: got %d %s", target, rr.Code, rr.Body)
		}
	}
	if calls != 1 {
		t.Fatalf("got %d dispatches, want one", calls)
	}

	for _, tc := range []struct {
		result string
		err    error
		status int
		code   string
	}{
		{"", modproto.ModuleUnavailable("tasks"), 503, "module_unavailable"},
		{"", &modproto.ServiceError{Status: 409, Code: "retry", Msg: "wait", Data: map[string]any{"seq": json.Number("9007199254740993")}}, 409, "retry"},
		{"", errors.New("private"), 500, "internal"},
		{"", &modproto.ServiceError{Status: 409, Code: "retry", Msg: strings.Repeat("x", 64<<10)}, 500, "internal"},
		{"null", nil, 500, "internal"},
		{"[]", nil, 500, "internal"},
		{"{", nil, 500, "internal"},
	} {
		a.cfg.CallModuleService = func(_ context.Context, _, _, _ string, _, out any) error {
			*out.(*json.RawMessage) = json.RawMessage(tc.result)
			return tc.err
		}
		rr := call(a, "POST", moduleCallPath, tok, body)
		if rr.Code != tc.status || errCode(t, rr) != tc.code || strings.Contains(rr.Body.String(), "private") {
			t.Errorf("got %d %.150s, want %d %s", rr.Code, rr.Body, tc.status, tc.code)
		}
		if tc.status == 409 {
			err := modproto.DecodeServiceError(rr.Body.Bytes(), rr.Code)
			var typed *modproto.ServiceError
			if !errors.As(err, &typed) || typed.Msg != "wait" || typed.Data["seq"] != json.Number("9007199254740993") {
				t.Errorf("lost details: %s", rr.Body)
			}
		}
	}
}

type serviceRunner chan string

func (r serviceRunner) Start(spec modulehost.SpawnSpec, _ io.Writer) (modulehost.ProcHandle, error) {
	for _, v := range spec.Env {
		if token, ok := strings.CutPrefix(v, "TARIBOY_MODULE_TOKEN="); ok {
			r <- token
			return waitingProcess(make(chan struct{})), nil
		}
	}
	return nil, errors.New("missing token")
}

type waitingProcess chan struct{}

func (p waitingProcess) Handshake() <-chan modulehost.HandshakeResult { return nil }
func (p waitingProcess) Done() <-chan struct{}                        { return p }
func (p waitingProcess) Stop(time.Duration) error                     { close(p); return nil }
func (p waitingProcess) Pid() int                                     { return 0 }

func TestApprovedServiceCall(t *testing.T) {
	reg := modulehost.NewTokenRegistry(nil)
	runner := make(serviceRunner, 2)
	h := readHost(t, reg, runner)

	const grant = "services.call:tasks:metrics.snapshot"
	dir := t.TempDir()
	for name, body := range map[string]string{"module.json": `{"name":"consumer","version":"1","protocol_version":2,"exec":"run","permissions":["` + grant + `"]}`, "run": "fake"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Install(dir, grant); err != nil {
		t.Fatal(err)
	}
	var tok string
	select {
	case tok = <-runner:
	case <-time.After(5 * time.Second):
		t.Fatal("missing token")
	}
	calls := 0
	a := New(Config{Tokens: reg, Log: quiet(), CallPublicService: func(_ context.Context, caller, target, name string, _, out any) error {
		calls++
		if caller != "consumer" || target != "tasks" || name != "metrics.snapshot" {
			t.Errorf("caller=%s target=%s name=%s", caller, target, name)
		}
		return json.Unmarshal([]byte("{}"), out)
	}})
	for _, path := range []string{strings.Replace(moduleCallPath, "tasks", "other", 1), strings.Replace(moduleCallPath, "metrics.snapshot", "metrics.read", 1)} {
		if rr := call(a, "POST", path, tok, "{}"); rr.Code != 403 {
			t.Fatalf("%s: %d", path, rr.Code)
		}
	}
	id, _ := reg.Resolve(tok)
	copyToken, _ := reg.Mint(id)
	if rr := call(a, "POST", moduleCallPath, copyToken, "{}"); rr.Code != 403 {
		t.Fatal("copied identity retained approval")
	}
	req := httptest.NewRequest("POST", moduleCallPath, strings.NewReader(`{"caller":"core"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set(modproto.HeaderCaller, "core")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	if w.Code != 200 || calls != 1 {
		t.Fatalf("%d: %s (%d calls)", w.Code, w.Body, calls)
	}
	if _, err := h.Disable("consumer"); err != nil {
		t.Fatal(err)
	}
	if rr := call(a, "POST", moduleCallPath, tok, "{}"); rr.Code != 401 {
		t.Fatal("disabled token still usable")
	}
	if _, err := h.Enable("consumer"); err != nil {
		t.Fatal(err)
	}
	select {
	case fresh := <-runner:
		if rr := call(a, "POST", moduleCallPath, fresh, "{}"); rr.Code != 200 {
			t.Fatalf("enabled token: %d", rr.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("missing replacement token")
	}
}

func eventToken(t *testing.T, reg *modulehost.TokenRegistry, name, fields, grant string) string {
	t.Helper()
	runner := make(serviceRunner, 2)
	h := readHost(t, reg, runner)
	dir := t.TempDir()
	manifest := `{"name":"` + name + `","version":"1","protocol_version":2,"exec":"run",` + fields + `}`
	for file, body := range map[string]string{"module.json": manifest, "run": "fake"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Install(dir); err == nil {
		t.Fatal("missing grant accepted")
	}
	if _, err := h.Install(dir, grant); err != nil {
		t.Fatal(err)
	}
	select {
	case tok := <-runner:
		return tok
	case <-time.After(5 * time.Second):
		t.Fatal("missing token")
	}
	return ""
}

func TestPublicEvent(t *testing.T) {
	reg := modulehost.NewTokenRegistry(nil)
	pub := eventToken(t, reg, "one", `"publishes":[{"type":"module.one.ready","version":2,"schema":{"type":"object","required":["n"],"properties":{"n":{"type":"integer"}}}}],"permissions":["events.publish:module.one.ready"]`, "events.publish:module.one.ready")
	sub := eventToken(t, reg, "two", `"events":["module.one.ready"],"permissions":["events.read","events.subscribe:module.one.ready"]`, "events.subscribe:module.one.ready")
	st := storetest.Open(t)
	a := New(Config{Tokens: reg, Events: modevents.New(st), Log: quiet()})
	const path = modproto.APIPrefix + "events"
	const body = `{"id":"abc","type":"module.one.ready","data":{"n":1}}`
	for bad, status := range map[string]int{
		strings.Replace(body, "one", "other", 1): 403, strings.Replace(body, "module.one.ready", "agent.removed", 1): 403,
		strings.Replace(body, "1", "false", 1): 400, body + "{}": 400, body[:10]: 400,
		strings.Replace(body, "abc", "", 1): 400, strings.Replace(body, "abc", strings.Repeat("x", 70000), 1): 413,
		strings.Replace(body, `"id"`, `"caller":"two","id"`, 1): 400, strings.Replace(body, `"n":1`, `"n":0,"n":1`, 1): 400,
	} {
		if rr := call(a, "POST", path, pub, bad); rr.Code != status {
			t.Errorf("%d want %d %s", rr.Code, status, rr.Body)
		}
	}
	for _, tok := range []string{pub, sub} {
		id, _ := reg.Resolve(tok)
		copyTok, _ := reg.Mint(id)
		if rr := call(a, "POST", path, copyTok, body); rr.Code != 403 {
			t.Fatalf("unapproved %d", rr.Code)
		}
		if rr := call(a, "GET", path+"?types=module.one.ready", copyTok, ""); rr.Code != 403 {
			t.Fatalf("unapproved read %d", rr.Code)
		}
	}
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+pub)
	a.ServeHTTP(lostReply{httptest.NewRecorder()}, req)
	rr := call(a, "GET", path, sub, "")
	rows := decodeEvents(t, rr.Body.Bytes())
	if len(rows) != 1 || rows[0].ID != "abc" || rows[0].Version != 2 {
		t.Fatal(rr.Body)
	}
	id, _ := reg.Resolve(sub)
	copyToken, _ := reg.Mint(id)
	if rr := call(a, "GET", path, copyToken, ""); rr.Code != 200 || len(decodeEvents(t, rr.Body.Bytes())) != 0 {
		t.Fatal(rr.Body)
	}
	if rr := call(a, "POST", path, pub, body); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"seq":1`) {
		t.Fatal(rr.Body)
	}
	if rr := call(a, "POST", path, pub, strings.Replace(body, "1", "2", 1)); rr.Code != 409 {
		t.Fatal(rr.Body)
	}
	if rr := call(a, "GET", path, sub, ""); len(decodeEvents(t, rr.Body.Bytes())) != 1 {
		t.Fatal(rr.Body)
	}
}

type lostReply struct{ *httptest.ResponseRecorder }

func (lostReply) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestPublicEventDeliveryDepth(t *testing.T) {
	reg := modulehost.NewTokenRegistry(nil)
	pub := eventToken(t, reg, "one", `"publishes":[{"type":"module.one.ready","version":1,"schema":{"type":"object"}}],"permissions":["events.publish:module.one.ready"]`, "events.publish:module.one.ready")
	sub := eventToken(t, reg, "two", `"events":["module.one.ready"],"permissions":["events.read","events.subscribe:module.one.ready"]`, "events.subscribe:module.one.ready")
	sock := readSocket(t, New(Config{Tokens: reg, Events: modevents.New(storetest.Open(t)), Log: quiet()}))
	publisher := modkit.NewClient(sock, pub)
	for _, tc := range []struct {
		id    string
		depth int
	}{{"too-deep", 9998}, {"one-over", 9996}, {"boundary", 9995}} {
		nested := json.RawMessage(strings.Repeat("[", tc.depth) + "0" + strings.Repeat("]", tc.depth))
		_, err := publisher.PublishEvent(t.Context(), modproto.PublishEventRequest{ID: tc.id, Type: "module.one.ready", Data: map[string]any{"nested": nested}})
		if tc.id == "boundary" {
			if err != nil {
				t.Fatal(err)
			}
		} else {
			var typed *modproto.ServiceError
			if !errors.As(err, &typed) || typed.Status != 400 {
				t.Errorf("%s: expected rejection, got %v", tc.id, err)
			}
		}
	}
	rows, err := modkit.NewClient(sock, sub).Events(t.Context(), 0, nil, 0)
	if err != nil || len(rows) != 1 || rows[0].ID != "boundary" || rows[0].Seq != 1 {
		t.Fatalf("got %d rows: %v", len(rows), err)
	}
}
