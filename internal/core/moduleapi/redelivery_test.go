package moduleapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	redeliveryPath = modproto.APIPrefix + "agents/alice/audit/redelivery"
	redeliveryBody = `{"iteration_id":"alice-1","subject":"T-1","failures":3,"pause_s":901,"last_status":"timeout"}`
)

func TestRedeliveryAuditAuth(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg})
	for _, tc := range []struct {
		name string
		id   modulehost.Identity
		want int
	}{
		{"missing", modulehost.Identity{}, 401},
		{"legacy", modulehost.Identity{Name: "tasks", Protocol: 1, Bundled: true, Permissions: []string{"audit.redelivery"}}, 403},
		{"external", modulehost.Identity{Name: "tasks", Protocol: 2, Permissions: []string{"audit.redelivery"}}, 403},
		{"other", modulehost.Identity{Name: "scripts", Protocol: 2, Bundled: true, Permissions: []string{"audit.redelivery"}}, 403},
		{"disk", modulehost.Identity{Name: "tasks", Protocol: 2, Bundled: true, Permissions: []string{"audit.redelivery"}}, 403},
	} {
		req := httptest.NewRequest("POST", redeliveryPath, strings.NewReader(redeliveryBody))
		if tc.id.Name != "" {
			tok, err := reg.Mint(tc.id)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-Module-Token", tok)
		}
		w := &environmentWriter{ResponseRecorder: httptest.NewRecorder()}
		before := time.Now()
		a.ServeHTTP(w, req)
		if w.Code != tc.want || w.read.Before(before.Add(operationIOTimeout)) || w.write != w.read || w.write.After(time.Now().Add(operationIOTimeout)) {
			t.Errorf("%s: status %d, want %d with bounded read/write deadlines", tc.name, w.Code, tc.want)
		}
	}
}

func redeliveryFixture(t *testing.T, permissions ...string) (*API, string) {
	t.Helper()
	reg := modulehost.NewTokenRegistry(nil)
	h := modulehost.NewHost(modulehost.HostConfig{
		Tokens: reg, Store: modulehost.NewStore(storetest.Open(t), time.Now),
		ModulesDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t),
	})
	t.Cleanup(h.StopAll)
	env, err := h.AddEmbedded(modulehost.Manifest{Name: "tasks", Version: "1", ProtocolVersion: 2, Permissions: permissions})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.StopEmbedded("tasks") })
	return New(Config{Tokens: reg, Agents: fakeAgents{views: []modproto.AgentView{{Name: "alice"}}},
		AuditRedelivery: func(string, modproto.RedeliveryAuditRequest) { t.Error("unexpected audit attempt") },
	}), env.Token
}

func TestRedeliveryAuditInvalid(t *testing.T) {
	t.Parallel()
	a, tok := redeliveryFixture(t, "audit.redelivery")
	reject := func(body string) {
		t.Helper()
		if rr := call(a, "POST", redeliveryPath, tok, body); rr.Code != 400 || strings.Contains(rr.Body.String(), "private") {
			t.Errorf("body %.120q: got %d %s, want sanitized 400", body, rr.Code, rr.Body)
		}
	}
	for _, s := range []string{"", "null", "[]", "{", "{}", redeliveryBody + " {}", strings.Replace(redeliveryBody, "T-1", "\xff", 1)} {
		reject(s)
	}
	for _, key := range []string{"path", "type", "source", "data", "seq", "agent", "Subject", "message", "subject", `sub\u006aect`} {
		reject(`{"` + key + `":"private",` + redeliveryBody[1:])
	}
	for _, field := range strings.Split(strings.Trim(redeliveryBody, "{}"), ",") {
		key, _, _ := strings.Cut(field, ":")
		body := strings.Replace(redeliveryBody, field, "", 1)
		body = strings.NewReplacer("{,", "{", ",,", ",", ",}", "}").Replace(body)
		reject(body)
		reject(strings.Replace(redeliveryBody, field, key+":null", 1))
	}
	for key, values := range map[string][]string{
		`"T-1"`:     {`""`, `"\uD800"`, `"\ud801\u0041"`, `"` + strings.Repeat("x", 257) + `"`, "1"},
		`"alice-1"`: {`""`, `"\udfff"`, `"` + strings.Repeat("é", 129) + `"`, "{}"},
		`"timeout"`: {`"ok"`, `"killed"`, `"failed"`, `"TIMEOUT"`, `"timeout "`},
		"3":         {"-1", "0", "65", "1.5", "18446744073709551616", `"1"`},
		"901":       {"-1", "0", "1e9", "9223372036854775808", `"1"`},
	} {
		for _, value := range values {
			reject(strings.Replace(redeliveryBody, key, value, 1))
		}
	}
	for _, chunked := range []bool{false, true} {
		req := httptest.NewRequest("POST", redeliveryPath, strings.NewReader(redeliveryBody+strings.Repeat(" ", maxBodyBytes)))
		if chunked {
			req.ContentLength = -1
		}
		req.Header.Set("X-Module-Token", tok)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != 413 {
			t.Errorf("chunked %v: got %d, want 413", chunked, w.Code)
		}
	}
	for name, want := range map[string]int{"..%2Fbob": 400, "bob": 404} {
		if rr := call(a, "POST", strings.Replace(redeliveryPath, "alice", name, 1), tok, redeliveryBody); rr.Code != want {
			t.Errorf("agent %s: got %d want %d", name, rr.Code, want)
		}
	}
}

func TestRedeliveryAuditOpaqueIDs(t *testing.T) {
	t.Parallel()
	a, tok := redeliveryFixture(t, "audit.redelivery")
	for _, tc := range []struct{ raw, want, status string }{
		{`"  Привет.1/!\t\n\uD834\uDD1E\\udfff\""`, "  Привет.1/!\t\n𝄞\\udfff\"", "no_i_am_done"},
		{`"�\ufffd"`, "��", "harness_error"},
		{`"` + strings.Repeat("é", 128) + `"`, strings.Repeat("é", 128), "timeout"},
	} {
		count := 0
		a.cfg.AuditRedelivery = func(name string, req modproto.RedeliveryAuditRequest) {
			count++
			if name != "alice" || req.Subject != tc.want || req.IterationID != tc.want || req.Failures != 64 || req.PauseS != 1 || req.LastStatus != tc.status {
				t.Errorf("unexpected attempt for %q: %+v", name, req)
			}
		}
		body := strings.NewReplacer(`"T-1"`, tc.raw, `"alice-1"`, tc.raw, "timeout", tc.status, "3", "64", "901", "1").Replace(redeliveryBody)
		if rr := call(a, "POST", redeliveryPath, tok, body); rr.Code != 200 || count != 1 {
			t.Errorf("status %d, attempts %d", rr.Code, count)
		}
	}
}

type redeliveryAgents struct {
	fakeAgents
	beforeReturn func()
}

func (r redeliveryAgents) GetAgent(name string) (modproto.AgentView, bool, error) {
	r.beforeReturn()
	return r.fakeAgents.GetAgent(name)
}

func TestRedeliveryAuditDispatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		want int
	}{
		{"ungranted", 403}, {"revoked", 401}, {"revoke", 401}, {"stopping", 503}, {"stop", 503}, {"cancel", 503}, {"unavailable", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			permission := "audit.redelivery"
			if tc.name == "ungranted" {
				permission = "agents.read"
			}
			a, tok := redeliveryFixture(t, permission)
			done := make(chan struct{})
			a.cfg.DaemonDone = done
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch tc.name {
			case "revoked":
				a.cfg.Tokens.Revoke(tok)
			case "stopping":
				a.StopOperations()
			case "unavailable":
				a.cfg.AuditRedelivery = nil
			}
			a.cfg.Agents = redeliveryAgents{a.cfg.Agents.(fakeAgents), func() {
				switch tc.name {
				case "revoke":
					a.cfg.Tokens.Revoke(tok)
				case "stop":
					close(done)
				case "cancel":
					cancel()
				default:
					t.Error("unexpected agent lookup")
				}
			}}
			req := httptest.NewRequestWithContext(ctx, "POST", redeliveryPath, strings.NewReader(redeliveryBody))
			req.Header.Set("X-Module-Token", tok)
			w := httptest.NewRecorder()
			a.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Errorf("got %d want %d", w.Code, tc.want)
			}
		})
	}
}
