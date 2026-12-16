package moduleapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	agentBuild     = "images/agent-build"
	autoBuild      = "images/auto-build"
	removed        = "stores/removed"
	agentBuildBody = `{"agent":"alice","name":"one","tag":"","path":"./my image"}`
	autoBody       = `{"selector":"my.store/my-image"}`
	removedBody    = `{"name":"alias","source":" /tmp/my Store "}`
)

type storeCallbackRecorder struct {
	request any
	run     func(context.Context) error
}

func (p *storeCallbackRecorder) record(ctx context.Context, req any) error {
	p.request = req
	if p.run != nil {
		return p.run(ctx)
	}
	return nil
}

func (p *storeCallbackRecorder) BuildAgentImage(ctx context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	return modproto.AgentImageBuildResult{Name: req.Name, Tag: "latest", Tags: []string{"latest"}, Digest: "digest"}, p.record(ctx, req)
}

func (p *storeCallbackRecorder) BuildAutoImage(ctx context.Context, selector string) error {
	return p.record(ctx, selector)
}

func (p *storeCallbackRecorder) StoreRemoved(ctx context.Context, req modproto.StoreRemovedRequest) error {
	return p.record(ctx, req)
}

func callbackRequest(t *testing.T, path, tok, raw string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), "POST", modproto.APIPrefix+path, strings.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestStoreCallbackGuard(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "stores.callbacks")
	missing := storesToken(t, reg, "images.portable")
	disk, _ := reg.Mint(modulehost.Identity{Name: "stores", Bundled: true, Protocol: 2, Permissions: []string{"stores.callbacks"}})
	wrong := readToken(t, reg, "images.latest")
	id, _ := reg.Resolve(wrong)
	id.Permissions[0] = "stores.callbacks" // test dispatch independently of manifest admission
	if resolved, ok := reg.Resolve(wrong); !ok || resolved.Name == "stores" || !slices.Contains(resolved.Permissions, modproto.PermStoresCallbacks) {
		t.Fatal("expected a different module with the stores.callbacks grant")
	}
	p := &storeCallbackRecorder{}
	a := New(Config{Tokens: reg, StoreCallbacks: p})
	h := a.PrivateHandler()
	absent := New(Config{Tokens: reg}).PrivateHandler()
	for path, body := range map[string]string{agentBuild: agentBuildBody, autoBuild: autoBody, removed: removedBody} {
		for _, tc := range []struct {
			h      http.Handler
			token  string
			status int
		}{{a, tok, 404}, {h, "missing", 401}, {h, missing, 403}, {h, disk, 403}, {h, wrong, 403}, {absent, tok, 503}} {
			r := callbackRequest(t, path, tc.token, body)
			r.Header.Set("X-Tariboy-Caller", "stores")
			w := transferCall(tc.h, r)
			if w.Code != tc.status || w.read.IsZero() || w.write.IsZero() {
				t.Errorf("%s: got %d %s, want bounded %d", path, w.Code, w.Body, tc.status)
			}
		}
	}
	if p.request != nil {
		t.Errorf("unauthorized call: %v", p.request)
	}
}

func TestStoreCallbackDispatch(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	p := &storeCallbackRecorder{}
	h := New(Config{Tokens: reg, StoreCallbacks: p}).PrivateHandler()
	for _, tc := range []struct {
		path, body      string
		request, result any
	}{
		{agentBuild, agentBuildBody, modproto.AgentImageBuildRequest{Agent: "alice", Name: "one", Path: "./my image"}, modproto.AgentImageBuildResult{Name: "one", Tag: "latest", Tags: []string{"latest"}, Digest: "digest"}},
		{autoBuild, autoBody, "my.store/my-image", modproto.StoreCallbackResult{Completed: true}},
		{removed, removedBody, modproto.StoreRemovedRequest{Name: "alias", Source: " /tmp/my Store "}, modproto.StoreCallbackResult{Completed: true}},
	} {
		tok := storesToken(t, reg, "stores.callbacks")
		w := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
		p.run = func(ctx context.Context) error {
			if !w.read.IsZero() || !w.write.IsZero() {
				t.Error("connection deadline during callback")
			}
			reg.Revoke(tok) // committed writes still succeed
			return nil
		}
		h.ServeHTTP(w, callbackRequest(t, tc.path, tok, tc.body))
		got := reflect.New(reflect.TypeOf(tc.result))
		if w.Code != 200 || w.write.IsZero() || p.request != tc.request || modproto.DecodeServiceResult(w.Body.Bytes(), got.Interface()) != nil || !reflect.DeepEqual(got.Elem().Interface(), tc.result) {
			t.Errorf("%s: request=%+v response=%d %s", tc.path, p.request, w.Code, w.Body)
		}
	}
}

func TestStoreCallbackInvalid(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "stores.callbacks")
	p := &storeCallbackRecorder{}
	h := New(Config{Tokens: reg, StoreCallbacks: p}).PrivateHandler()
	for _, tc := range []struct {
		path, body, code string
	}{
		{agentBuild, strings.Replace(agentBuildBody, "alice", "../alice", 1), "bad_request"},
		{agentBuild, strings.Replace(agentBuildBody, "one", "", 1), "missing_args"},
		{agentBuild, strings.Replace(agentBuildBody, "./my image", "", 1), "missing_args"},
		{agentBuild, strings.Replace(agentBuildBody, `"tag":"",`, "", 1), "bad_request"},
		{agentBuild, strings.Replace(agentBuildBody, "./my image", `x\u0000y`, 1), "bad_request"},
		{autoBuild + "?force=true", autoBody, "bad_request"},
		{autoBuild, autoBody + " {}", "bad_json"},
		{autoBuild, `{"selector":"a/b","force":true}`, "bad_request"},
		{autoBuild, `{"selector":"a/b","initiator":"auto"}`, "bad_request"},
		{autoBuild, `{"selector":"a/b","path":"/tmp"}`, "bad_request"},
		{autoBuild, `{"selector":"a/b","selector":"a/c"}`, "bad_request"},
		{autoBuild, `{"selector":"a/.."}`, "bad_request"},
		{autoBuild, `{"selector":"./b"}`, "bad_request"},
		{autoBuild, `{"selector":"a/b/c"}`, "bad_request"},
		{autoBuild, `{"selector":"a/b:latest"}`, "bad_request"},
		{autoBuild, `{"selector":"a"}`, "bad_request"},
		{removed, `{"name":"..","source":"ok"}`, "bad_request"},
		{removed, `{"name":"alias","source":" "}`, "bad_request"},
	} {
		w := transferCall(h, callbackRequest(t, tc.path, tok, tc.body))
		if w.Code != 400 || errCode(t, w.ResponseRecorder) != tc.code {
			t.Errorf("invalid %s %s: got %d %s", tc.path, tc.body, w.Code, w.Body)
		}
	}
	r := callbackRequest(t, autoBuild, tok, autoBody)
	r.Header.Set("Content-Type", "text/plain")
	if w := transferCall(h, r); w.Code != 400 {
		t.Errorf("invalid media: %d", w.Code)
	}
	r = callbackRequest(t, autoBuild, tok, autoBody+strings.Repeat(" ", 1<<20))
	r.ContentLength = -1
	if w := transferCall(h, r); w.Code != 413 || p.request != nil {
		t.Errorf("oversize: %d, unexpected request=%v", w.Code, p.request)
	}
}

func TestStoreCallbackErrors(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "stores.callbacks")
	p := &storeCallbackRecorder{}
	h := New(Config{Tokens: reg, StoreCallbacks: p, Log: quiet()}).PrivateHandler()
	for _, tc := range []struct {
		path, body string
		status     int
		code, msg  string
	}{
		{agentBuild, agentBuildBody, 404, "capability_disabled", "image-creator disabled"},
		{agentBuild, strings.Replace(agentBuildBody, "one", "Bad Ref", 1), 400, "build_failed", "invalid image name"},
		{autoBuild, autoBody, 409, "image_version_conflict", "version exists"},
		{removed, removedBody, 503, "unavailable", "cannot mark removed"},
	} {
		p.run = func(context.Context) error {
			return &modproto.ServiceError{Status: tc.status, Code: tc.code, Msg: tc.msg, Data: map[string]any{"hint": "details"}}
		}
		w := transferCall(h, callbackRequest(t, tc.path, tok, tc.body))
		var e *modproto.ServiceError
		if !errors.As(modproto.DecodeServiceError(w.Body.Bytes(), w.Code), &e) || e.Status != tc.status || e.Code != tc.code || e.Msg != tc.msg || !reflect.DeepEqual(e.Data, map[string]any{"hint": "details"}) {
			t.Errorf("%s: got %d %s", tc.path, w.Code, w.Body)
		}
	}
	for _, e := range []error{errors.New("private"), &modproto.ServiceError{Status: 400, Code: "build_failed", Msg: strings.Repeat("<", modproto.MaxServiceErrorBody)}} {
		p.run = func(context.Context) error { return e }
		w := transferCall(h, callbackRequest(t, agentBuild, tok, agentBuildBody))
		if w.Code != 500 || w.Body.Len() > modproto.MaxServiceErrorBody || strings.Contains(w.Body.String(), "private") {
			t.Errorf("unbounded or private error: %d %.150s", w.Code, w.Body)
		}
	}
}

func TestStoreCallbackLifetime(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"upload", "wait"} {
		for _, reason := range []string{"revoke", "stop", "daemon", "client"} {
			t.Run(phase+"/"+reason, func(t *testing.T) {
				reg := modulehost.NewTokenRegistry(nil)
				tok := storesToken(t, reg, "stores.callbacks")
				p := &storeCallbackRecorder{}
				done := make(chan struct{})
				a := New(Config{Tokens: reg, StoreCallbacks: p, DaemonDone: done})
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r := callbackRequest(t, autoBuild, tok, autoBody).WithContext(ctx)
				want := 503
				stop := func() { close(done) }
				switch reason {
				case "revoke":
					stop = func() { reg.Revoke(tok) }
					want = 401
				case "stop":
					stop = a.StopOperations
				case "client":
					stop = cancel
				}
				if phase == "upload" {
					r.Body = io.NopCloser(revokingBody{r.Body, sync.OnceFunc(stop)})
				} else {
					p.run = func(ctx context.Context) error {
						stop()
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(3 * time.Second):
							t.Fatal("build wait was not canceled")
						}
						return nil
					}
				}
				w := transferCall(a.PrivateHandler(), r)
				if w.Code != want || (p.request == nil) != (phase == "upload") {
					t.Errorf("got %d %q, dispatched %v", w.Code, w.Body, p.request)
				}
			})
		}
	}
}

func TestStoreCallbackToolDrain(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok := storesToken(t, reg, "stores.callbacks")
	active := true
	p := &storeCallbackRecorder{run: func(ctx context.Context) error { return ctx.Err() }}
	a := New(Config{Tokens: reg, StoreCallbacks: p, HasActiveTools: func(id modulehost.Identity) bool { return active && id.Name == "stores" }})
	a.StopOperations()
	r := callbackRequest(t, agentBuild, tok, agentBuildBody)
	r.Body = io.NopCloser(revokingBody{r.Body, func() { active = false }})
	if w := transferCall(a.PrivateHandler(), r); w.Code != 503 || p.request != nil {
		t.Errorf("tool released during upload: got %d %q, dispatched %v", w.Code, w.Body, p.request)
	}
	for _, tc := range []struct {
		path, body string
		active     bool
		want       int
	}{
		{agentBuild, agentBuildBody, true, 200},
		{agentBuild, agentBuildBody, false, 503},
		{autoBuild, autoBody, true, 503},
		{removed, removedBody, true, 503},
	} {
		active = tc.active
		p.request = nil
		w := transferCall(a.PrivateHandler(), callbackRequest(t, tc.path, tok, tc.body))
		if w.Code != tc.want || (p.request != nil) != (tc.want == 200) {
			t.Errorf("%s active=%v got %d %s, dispatched %v", tc.path, active, w.Code, w.Body, p.request)
		}
	}
}

func TestSchedulerIdentity(t *testing.T) {
	t.Parallel()
	reg := newMailFixture(t).reg
	untrusted := module("scheduler.callbacks")
	untrusted.Name = "scheduler"
	untrusted.Bundled = true
	disk, _ := reg.Mint(untrusted)
	wrong := readToken(t, reg, "images.latest")
	id, _ := reg.Resolve(wrong)
	id.Permissions[0] = "scheduler.callbacks"
	denied := callbackToken(t, reg, "scheduler", "mail.send")
	h := New(Config{Tokens: reg}).PrivateHandler()
	for _, token := range []string{disk, wrong, denied} {
		for _, path := range []string{"scheduler/mail", "scheduler/disabled-periods"} {
			w := transferCall(h, callbackRequest(t, path, token, "{}"))
			if w.Code != 403 {
				t.Fatalf("%s: %d %v", path, w.Code, w.Body)
			}
		}
	}
}
