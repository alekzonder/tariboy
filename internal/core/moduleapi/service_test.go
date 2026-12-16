package moduleapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	moduleCallPath   = modproto.APIPrefix + "modules/tasks/services/metrics.snapshot"
	imagesPath       = modproto.APIPrefix + "iterations/images"
	latestImagesPath = modproto.APIPrefix + "images/latest"
	usagePath        = modproto.APIPrefix + "ai/usage/by-iteration"
)

func readToken(t *testing.T, reg *plugins.TokenRegistry, grants ...string) string {
	t.Helper()
	host := plugins.NewHost(plugins.HostConfig{Tokens: reg, PluginsDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t)})
	t.Cleanup(host.StopAll)
	env, err := host.AddEmbedded(plugins.Manifest{Name: "reports", ProtocolVersion: 2, Version: "1", Permissions: grants})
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
	reg := plugins.NewTokenRegistry(nil)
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
			id := plugins.Identity{Name: "reports", Protocol: 1, Bundled: true, Permissions: []string{tc.grant}}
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
			req.Header.Set("X-Plugin-Token", tok)
			rr := httptest.NewRecorder()
			a.ServeHTTP(rr, req)
			if rr.Code != 413 || errCode(t, rr) != "too_large" {
				t.Errorf("oversize: got %d %s", rr.Code, rr.Body)
			}
			req = httptest.NewRequest("POST", tc.path, revokingBody{strings.NewReader(tc.body), func() { reg.Revoke(tok) }})
			req.Header.Set("X-Plugin-Token", tok)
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
	reg := plugins.NewTokenRegistry(nil)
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
	req.Header.Set("X-Plugin-Token", tok)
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
