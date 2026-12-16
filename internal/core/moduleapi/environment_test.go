package moduleapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	environmentPath = modproto.APIPrefix + "runtime/environment"
	globalBody      = `{"scope":"global"}`
	agentBody       = `{"scope":"agent","agent":"alice"}`
)

func environmentIdentity() modulehost.Identity {
	return modulehost.Identity{Name: "worker", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermRuntimeEnvironment}}
}

type environmentWriter struct {
	*httptest.ResponseRecorder
	read, write time.Time
	onResume    func()
	suspended   bool
}

func (w *environmentWriter) SetReadDeadline(d time.Time) error {
	w.read = d
	return nil
}

func (w *environmentWriter) SetWriteDeadline(d time.Time) error {
	if w.suspended && !d.IsZero() && w.onResume != nil {
		w.onResume()
	}
	w.suspended = d.IsZero()
	w.write = d
	return nil
}

func TestRuntimeEnvironmentAuth(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Environment: func(context.Context, string) (string, []string, error) {
		t.Error("provider called without authorization")
		return "", nil, nil
	}})
	id := environmentIdentity()
	valid, _ := reg.Mint(id)
	revoked, _ := reg.Mint(id)
	reg.Revoke(revoked)
	id.Protocol = 1
	legacy, _ := reg.Mint(id)
	id.Protocol, id.Bundled = 2, false
	external, _ := reg.Mint(id)
	id.Bundled, id.Permissions = true, []string{modproto.PermAgentsRead, modproto.PermAgentsRuntime}
	unpermitted, _ := reg.Mint(id)
	for _, tc := range []struct {
		token string
		want  int
	}{
		{"", 401}, {"unknown", 401}, {revoked, 401}, {legacy, 403}, {external, 403}, {unpermitted, 403}, {valid, 503},
	} {
		if tc.token == valid {
			a.cfg.Environment = nil
		}
		req := httptest.NewRequest("POST", environmentPath, strings.NewReader(globalBody))
		req.Header.Set("X-Module-Token", tc.token)
		w := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
		before := time.Now().Add(4 * time.Second)
		a.ServeHTTP(w, req)
		if w.Code != tc.want || strings.Contains(w.Body.String(), "plg-") || w.read.Before(before) || w.write != w.read || w.write.After(time.Now().Add(4*time.Second)) {
			t.Errorf("status %d, want %d with four-second deadlines and no credential", w.Code, tc.want)
		}
	}
}

func environmentFixture(t *testing.T, provider EnvironmentFunc) (*API, string, chan struct{}) {
	t.Helper()
	reg := modulehost.NewTokenRegistry(nil)
	tok, err := reg.Mint(environmentIdentity())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	a := New(Config{Tokens: reg, Environment: provider, DaemonDone: done})
	return a, tok, done
}

func TestRuntimeEnvironmentInvalidRequest(t *testing.T) {
	t.Parallel()
	a, tok, done := environmentFixture(t, func(context.Context, string) (string, []string, error) {
		t.Error("dispatched invalid request")
		return "", nil, nil
	})
	for i, body := range []string{
		"", "null", "[]", "{}", "{", globalBody + " {}", `{"scope":"global"`,
		`{"Scope":"global"}`, `{"scope":"global","scope":"global"}`,
		`{"agent":"alice"}`, `{"scope":"agent"}`, `{"scope":null}`, `{"scope":42}`,
		`{"scope":"global","agent":null}`, `{"scope":"global","agent":""}`,
		`{"scope":"global","agent":"alice"}`, `{"scope":"global","cwd":"/"}`,
		`{"scope":"agent","agent":""}`, `{"scope":"agent","agent":"../a"}`,
		`{"scope":"agent","agent":"alice","agent":"bob"}`,
		`{"scope":"agent","agent":"alice","Agent":"bob"}`,
		`{"scope":"AGENT","agent":"alice"}`, `{"scope":"user"}`,
		`{"scope":"global","argv":[]}`, `{"scope":"global","profile":"private"}`,
	} {
		if rr := call(a, "POST", environmentPath, tok, body); rr.Code != 400 || strings.Contains(rr.Body.String(), "private") {
			t.Errorf("case %d: status %d, want sanitized 400", i, rr.Code)
		}
	}
	for _, chunked := range []bool{false, true} {
		req := httptest.NewRequest("POST", environmentPath, strings.NewReader(globalBody+strings.Repeat(" ", maxBodyBytes)))
		if chunked {
			req.ContentLength = -1
		}
		req.Header.Set("X-Module-Token", tok)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != 413 {
			t.Errorf("chunked=%t: status %d", chunked, w.Code)
		}
	}
	close(done)
	if rr := call(a, "POST", environmentPath, tok, globalBody); rr.Code != 503 {
		t.Error("allowed request after daemon stop")
	}
}

func TestRuntimeEnvironmentWire(t *testing.T) {
	t.Parallel()
	const cwd = "/tmp/\xff"
	env := []string{"EMPTY=", "A\xff=b\nc=d", "A B=z"}
	a, tok, _ := environmentFixture(t, func(ctx context.Context, name string) (string, []string, error) {
		until, ok := ctx.Deadline()
		if !ok || time.Until(until) > 31*time.Second || time.Until(until) < 29*time.Second {
			t.Error("unexpected provider timeout")
		}
		switch name {
		case "":
			return "", env, nil
		case "alice":
			return cwd, env, nil
		default:
			t.Error("wrong agent")
			return "", nil, nil
		}
	})
	for body, dir := range map[string]string{globalBody: "", agentBody: cwd} {
		w := call(a, "POST", environmentPath, tok, body)
		want := base64.StdEncoding.EncodeToString([]byte(dir + "\x00EMPTY=\x00A\xff=b\nc=d\x00A B=z\x00"))
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"ok":true,"result":{"data":"`+want+`"}}` {
			t.Errorf("unexpected environment response (status %d)", w.Code)
		}
	}
}

func TestRuntimeEnvironmentLimits(t *testing.T) {
	t.Parallel()
	const cwd = "/a"
	large := "X=" + strings.Repeat("x", modproto.MaxEnvironmentBytes-len(cwd)-4)
	many := make([]string, modproto.MaxEnvironmentEntries+1)
	for i := range many {
		many[i] = "E="
	}
	for i, tc := range []struct {
		body, dir string
		env       []string
		status    int
	}{
		{agentBody, cwd, []string{large}, 200},
		{agentBody, cwd, []string{large + "x"}, 503},
		{globalBody, "", many[:len(many)-1], 200},
		{globalBody, "", many, 503},
		{globalBody, "", nil, 200},
		{globalBody, cwd, nil, 503},
		{agentBody, "relative", nil, 503},
		{agentBody, "", nil, 503},
		{agentBody, "/a\x00B=v", nil, 503},
		{globalBody, "", []string{"A=1\x00B=2"}, 503},
		{globalBody, "", []string{"=x"}, 503},
		{globalBody, "", []string{"A"}, 503},
		{globalBody, "", []string{"TARIBOY_MODULE_TOKEN=private"}, 503},
	} {
		a, tok, _ := environmentFixture(t, func(context.Context, string) (string, []string, error) { return tc.dir, tc.env, nil })
		w := call(a, "POST", environmentPath, tok, tc.body)
		if w.Code != tc.status || w.Body.Len() > 12<<20 {
			t.Errorf("case %d: status %d, response size %d", i, w.Code, w.Body.Len())
		}
	}
}

func TestRuntimeEnvironmentErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		body   string
		err    error
		status int
		code   string
	}{
		{agentBody, fmt.Errorf("private: %w", agent.ErrNotFound), 404, "agent_not_found"},
		{globalBody, agent.ErrNotFound, 503, "unavailable"},
		{agentBody, errors.New("private"), 503, "unavailable"},
		{agentBody, context.DeadlineExceeded, 503, "unavailable"},
		{globalBody, &modproto.LaunchError{AgentDir: "/private", Msg: "private"}, 422, "launch_failed"},
		{agentBody, &modproto.LaunchError{AgentDir: "/private", Msg: "private"}, 422, "launch_failed"},
	} {
		a, tok, _ := environmentFixture(t, func(context.Context, string) (string, []string, error) {
			return "/private", []string{"PRIVATE=x"}, tc.err
		})
		var log bytes.Buffer
		a.cfg.Log = slog.New(slog.NewTextHandler(&log, nil))
		w := call(a, "POST", environmentPath, tok, tc.body)
		var env struct {
			Error struct{ Code, Message string }
		}
		if w.Code != tc.status || json.Unmarshal(w.Body.Bytes(), &env) != nil || env.Error.Code != tc.code || env.Error.Message == "" || w.Body.Len() > 64<<10 {
			t.Errorf("status %d, want sanitized %d %s", w.Code, tc.status, tc.code)
		}
		for _, s := range []string{"private", tok, `"result"`, `"details"`} {
			if strings.Contains(w.Body.String(), s) || strings.Contains(log.String(), s) {
				t.Error("sensitive error disclosure")
			}
		}
	}
}

func TestRuntimeEnvironmentRevokeWhileReading(t *testing.T) {
	t.Parallel()
	a, tok, _ := environmentFixture(t, func(context.Context, string) (string, []string, error) {
		t.Error("provider called after revocation")
		return "", nil, nil
	})
	reader, writer := io.Pipe()
	defer time.AfterFunc(2*time.Second, func() { reader.Close() }).Stop()
	defer writer.Close()
	req := httptest.NewRequest("POST", environmentPath, reader)
	req.Header.Set("X-Module-Token", tok)
	w := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer reader.Close()
		a.ServeHTTP(w, req)
	}()
	if _, err := io.WriteString(writer, "{"); err != nil {
		t.Fatal(err)
	}
	a.cfg.Tokens.Revoke(tok)
	if _, err := io.WriteString(writer, globalBody[1:]); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	select {
	case <-finished:
		if w.Code != 401 {
			t.Errorf("status after revocation %d", w.Code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked after revocation")
	}
}

func TestRuntimeEnvironmentCancellation(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"sourcing", "reply"} {
		for _, cause := range []string{"revoke", "stop", "daemon", "client"} {
			t.Run(when+"/"+cause, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var interrupt func()
				w := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
				a, tok, done := environmentFixture(t, func(work context.Context, name string) (string, []string, error) {
					if !w.write.IsZero() || !w.read.IsZero() {
						t.Error("I/O deadlines active while sourcing")
					}
					if when == "sourcing" {
						interrupt()
						select {
						case <-work.Done():
						case <-time.After(2 * time.Second):
							t.Fatal("provider was not canceled")
						}
					}
					return "", []string{"SECRET=private"}, nil
				})
				interrupt = func() {
					switch cause {
					case "revoke":
						a.cfg.Tokens.Revoke(tok)
					case "stop":
						a.StopOperations()
					case "daemon":
						close(done)
					case "client":
						cancel()
					}
				}
				if when == "reply" {
					w.onResume = interrupt
				}
				req := httptest.NewRequestWithContext(ctx, "POST", environmentPath, strings.NewReader(globalBody))
				req.Header.Set("X-Module-Token", tok)
				before := time.Now().Add(4 * time.Second)
				a.ServeHTTP(w, req)
				if w.write.Before(before) || w.write.After(time.Now().Add(4*time.Second)) || strings.Contains(w.Body.String(), `"result"`) {
					t.Error("missing response deadline or sent canceled result")
				}
				if cause == "revoke" && w.Code != 401 || (cause == "stop" || cause == "daemon") && w.Code != 503 {
					t.Errorf("unexpected status %d", w.Code)
				}
			})
		}
	}
}
