package moduleapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const referencePath = "/api/module/v1/agent-references"
const emptyPatch = `{"version":"0","hold":[],"release":[]}`

type moduleManifest = modulehost.Manifest

type referenceFixture struct {
	st      *store.Store
	host    *modulehost.Host
	tokens  *modulehost.TokenRegistry
	refs    *store.AgentReferences
	done    chan struct{}
	handler *moduleapi.API
	token   string
}

func newReferenceFixture(t *testing.T) *referenceFixture {
	t.Helper()
	return referenceFixtureWithTokens(t, modulehost.NewTokenRegistry(nil))
}

func referenceFixtureWithTokens(t *testing.T, tokens *modulehost.TokenRegistry) *referenceFixture {
	t.Helper()
	st := storetest.Open(t)
	f := &referenceFixture{st: st, tokens: tokens, refs: store.NewAgentReferences(st), done: make(chan struct{})}
	f.host = modulehost.NewHost(modulehost.HostConfig{
		Tokens:     f.tokens,
		ModulesDir: t.TempDir(), EmbeddedSocketDir: testutil.ShortDir(t),
	})
	t.Cleanup(f.host.StopAll)
	f.handler = moduleapi.New(moduleapi.Config{Tokens: f.tokens, References: f.refs, DaemonDone: f.done})
	f.token = f.register(t, moduleManifest{Name: "pools", ProtocolVersion: 2, Version: "1", Permissions: []string{"agents.references"}})
	return f
}

func (f *referenceFixture) register(t *testing.T, m moduleManifest) string {
	t.Helper()
	env, err := f.host.AddEmbedded(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.host.StopEmbedded(m.Name) })
	return env.Token
}

func (f *referenceFixture) agent(t *testing.T, name string) modproto.AgentReference {
	t.Helper()
	if _, err := f.st.DB.Exec(`INSERT INTO agents(name,image_ref) VALUES (?, 'i:1')`, name); err != nil {
		t.Fatal(err)
	}
	pair := modproto.AgentReference{Name: name}
	if err := f.st.DB.QueryRow(`SELECT incarnation FROM agent_identities WHERE name=?`, name).Scan(&pair.Incarnation); err != nil {
		t.Fatal(err)
	}
	return pair
}

type referenceRecorder struct {
	*httptest.ResponseRecorder
	read, write bool
}

func (w *referenceRecorder) SetReadDeadline(d time.Time) error {
	w.read = w.read || !d.IsZero()
	return nil
}

func (w *referenceRecorder) SetWriteDeadline(d time.Time) error {
	w.write = w.write || !d.IsZero()
	return nil
}

func referenceRequest(method, query, token, body string) *http.Request {
	req := httptest.NewRequest(method, referencePath+query, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func checkReferenceReply(t *testing.T, w *httptest.ResponseRecorder, status int, code string) json.RawMessage {
	t.Helper()
	var env struct {
		OK     bool
		Result json.RawMessage
		Error  struct{ Code string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || w.Code != status || env.OK != (status == 200) || env.Error.Code != code {
		t.Fatalf("want %d %q, got %d %.150s (%v)", status, code, w.Code, w.Body, err)
	}
	return env.Result
}

func (f *referenceFixture) call(t *testing.T, method, query, body string, status int, code string) json.RawMessage {
	t.Helper()
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, referenceRequest(method, query, f.token, body))
	if w.Body.Len() > 2<<20 {
		t.Fatalf("oversized response: %d bytes", w.Body.Len())
	}
	return checkReferenceReply(t, w, status, code)
}

func TestAgentReferenceAccess(t *testing.T) {
	t.Parallel()
	f := newReferenceFixture(t)
	production, err := modulehost.ManifestOf(tasksmodule.ProcessManifest("1"))
	if err != nil {
		t.Fatal(err)
	}
	if !production.HasPermission(modproto.PermAgentsReferences) {
		t.Fatal("production Tasks must declare agent references")
	}
	// A trusted Tasks identity still needs the explicit grant.
	withoutGrant := production
	withoutGrant.Permissions = slices.DeleteFunc(slices.Clone(production.Permissions), func(p string) bool {
		return p == modproto.PermAgentsReferences
	})
	tasksToken := f.register(t, withoutGrant)
	id, ok := f.tokens.Resolve(f.token)
	if !ok || !id.Bundled {
		t.Fatal("missing host identity")
	}
	mint := func(id modulehost.Identity) string {
		tok, err := f.tokens.Mint(id)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	copyToken := mint(id)
	id.Protocol = 1
	legacy := mint(id)
	revoked := f.register(t, moduleManifest{Name: "other", ProtocolVersion: 2, Version: "1", Permissions: []string{"agents.references"}})
	f.tokens.Revoke(revoked)
	stopped := moduleapi.New(moduleapi.Config{Tokens: f.tokens, References: f.refs})
	stopped.StopOperations()
	for _, tc := range []struct {
		handler *moduleapi.API
		token   string
		status  int
		code    string
	}{
		{f.handler, "", 401, "unauthorized"},
		{f.handler, revoked, 401, "unauthorized"},
		{f.handler, legacy, 403, "forbidden"},
		{f.handler, copyToken, 403, "forbidden"},
		{f.handler, tasksToken, 403, "forbidden"},
		{moduleapi.New(moduleapi.Config{Tokens: f.tokens}), f.token, 503, "unavailable"},
		{stopped, f.token, 503, "unavailable"},
	} {
		for _, method := range []string{"GET", "PATCH"} {
			w := &referenceRecorder{ResponseRecorder: httptest.NewRecorder()}
			tc.handler.ServeHTTP(w, referenceRequest(method, "", tc.token, emptyPatch))
			checkReferenceReply(t, w.ResponseRecorder, tc.status, tc.code)
			if !w.read || !w.write {
				t.Errorf("%s refused without I/O deadlines", method)
			}
		}
	}
}

func TestAgentReferenceAdmission(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"revoked", "reused", "daemon", "operations", "request"} {
		t.Run(reason, func(t *testing.T) {
			// A deterministic registry lets a second life reuse the token string.
			f := referenceFixtureWithTokens(t, modulehost.NewTokenRegistry(strings.NewReader(strings.Repeat("x", 48))))
			pair := f.agent(t, "a")
			conn, err := f.st.DB.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			waits := f.st.DB.Stats().WaitCount
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := referenceRequest("PATCH", "", f.token, holdJSON(t, "0", pair)).WithContext(ctx)
			w := httptest.NewRecorder()
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				f.handler.ServeHTTP(w, req)
			}()
			if !testutil.WaitFor(5*time.Second, func() bool { return f.st.DB.Stats().WaitCount > waits }) {
				t.Fatal("patch did not queue for writer")
			}
			status, code := 503, "unavailable"
			switch reason {
			case "revoked":
				f.tokens.Revoke(f.token)
				status, code = 401, "unauthorized"
			case "reused":
				f.host.StopEmbedded("pools")
				next := f.register(t, moduleManifest{Name: "pools", ProtocolVersion: 2, Version: "1", Permissions: []string{"agents.references"}})
				if next != f.token {
					t.Fatal("expected same token string")
				}
				status, code = 401, "unauthorized"
			case "daemon":
				close(f.done)
			case "operations":
				f.handler.StopOperations()
			case "request":
				cancel()
			}
			if err := conn.Close(); err != nil {
				t.Fatal(err)
			}
			<-finished
			checkReferenceReply(t, w, status, code)
			page, err := f.refs.Page(t.Context(), "pools", 0, 1, "")
			if err != nil || page.Total != 0 || page.Version != "0" {
				t.Fatalf("after %s: %+v, %v", reason, page, err)
			}
		})
	}
}

func holdJSON(t *testing.T, v string, pairs ...modproto.AgentReference) string {
	t.Helper()
	b, err := json.Marshal(modproto.AgentReferencePatch{Version: v, Hold: pairs, Release: []modproto.AgentReference{}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *referenceFixture) patch(t *testing.T, body string) string {
	t.Helper()
	raw := f.call(t, "PATCH", "", body, 200, "")
	var result modproto.AgentReferenceResult
	if json.Unmarshal(raw, &result) != nil || !modproto.ValidAgentIncarnation(result.Version) {
		t.Fatalf("bad patch response %.120s", raw)
	}
	return result.Version
}

func (f *referenceFixture) page(t *testing.T, query, version string, total int64, pairs ...modproto.AgentReference) {
	t.Helper()
	raw := f.call(t, "GET", query, "", 200, "")
	var page modproto.AgentReferencePage
	if json.Unmarshal(raw, &page) != nil || page.References == nil || page.Version != version || page.Total != total || !slices.Equal(page.References, pairs) {
		t.Fatalf("bad page for %s: %.120s", query, raw)
	}
}

func TestAgentReferenceWire(t *testing.T) {
	t.Parallel()
	f := newReferenceFixture(t)
	a := f.agent(t, "a")
	b := f.agent(t, "b")
	for _, q := range []string{
		"offset=-1", "offset=9223372036854775808", "offset=1", "offset=",
		"limit=", "limit=0", "limit=501", "limit=1.5", "limit=x",
		"version=", "version=x", "version=%xx", "owner=tasks",
		"offset=0&offset=0", "limit=1&limit=2", "version=0&version=0",
	} {
		f.call(t, "GET", "?"+q, "", 400, "bad_request")
	}
	f.call(t, "PATCH", "?module=tasks", emptyPatch, 400, "bad_request")
	for _, body := range []string{"", "{", emptyPatch + " {}", emptyPatch + "\xff"} {
		f.call(t, "PATCH", "", body, 400, "bad_json")
	}
	valid := holdJSON(t, "0", a)
	for _, body := range []string{
		"null", "{}", `{"hold":[],"release":[]}`, `{"version":"0","release":[]}`, `{"version":"0","hold":[]}`,
		`{"version":"0","hold":null,"release":[]}`, `{"version":"0","hold":[],"release":null}`,
		`{"version":"0","hold":[],"release":[null]}`, `{"version":"0","hold":[],"release":{}}`,
		`{"version":"0","version":"0","hold":[],"release":[]}`,
		`{"owner":"x",` + emptyPatch[1:], strings.Replace(emptyPatch, "hold", "Hold", 1),
		strings.Replace(valid, `"0"`, `"x"`, 1), strings.Replace(valid, a.Incarnation, "0", 1),
		strings.Replace(valid, "name", "Name", 1), strings.Replace(valid, `"name"`, `"foo":0,"name"`, 1),
		strings.Replace(valid, `"name"`, `"na\u006de":"a","name"`, 1),
		strings.Replace(valid, `"incarnation"`, `"incarnation":null,"incarnation"`, 1),
		strings.Replace(valid, `"release":[]`, `"release":[{"name":"b","incarnation":"`+b.Incarnation+`"}]`, 1),
		holdJSON(t, "0", a, a),
	} {
		f.call(t, "PATCH", "", body, 400, "bad_request")
	}
	for _, name := range []string{"", "A", " a", "_a", "a/b", "a<", "a&", `a"`, "å"} {
		f.call(t, "PATCH", "", holdJSON(t, "0", modproto.AgentReference{Name: name, Incarnation: a.Incarnation}), 400, "bad_request")
	}
	f.page(t, "", "0", 0)
	f.call(t, "PATCH", "", holdJSON(t, "0", modproto.AgentReference{Name: "a", Incarnation: b.Incarnation}), 409, "agent_changed")
	end, err := f.refs.BeginRemoval(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	f.call(t, "PATCH", "", valid, 409, "agent_removing")
	end()
	v := f.patch(t, strings.Replace(holdJSON(t, "0", b, a), `"a"`, `"\u0061"`, 1))
	f.page(t, "?limit=1", v, 2, a)
	f.page(t, "?offset=1&version="+v, v, 2, b)
	f.call(t, "GET", "?offset=1&version=0", "", 409, "reference_conflict")
	f.call(t, "PATCH", "", emptyPatch, 409, "reference_conflict")
	v = f.patch(t, `{"version":"`+v+`","hold":[],"release":[{"name":"a","incarnation":"`+a.Incarnation+`"}]}`)
	f.page(t, "", v, 1, b)
	f.token = f.register(t, moduleManifest{Name: "other", ProtocolVersion: 2, Version: "1", Permissions: []string{"agents.references"}})
	f.page(t, "", "0", 0)
	f.patch(t, emptyPatch)
}

func TestAgentReferenceCounts(t *testing.T) {
	t.Parallel()
	f := newReferenceFixture(t)
	pairs := make([]modproto.AgentReference, 501)
	for i := range pairs {
		pairs[i] = f.agent(t, fmt.Sprintf("a%03d", i))
	}
	f.call(t, "PATCH", "", holdJSON(t, "0", pairs...), 400, "bad_request")
	v := f.patch(t, holdJSON(t, "0", pairs[:500]...))
	v = f.patch(t, holdJSON(t, v, pairs[500]))
	f.page(t, "", v, 501, pairs[:500]...)
	f.page(t, "?offset=500&limit=500&version="+v, v, 501, pairs[500])
}

// Exercise the operator's 1 MiB request through the gateway and the Tasks
// pool command, including the actual membership check against a stored agent.
func bindLongMember(t *testing.T, st *store.Store, name string) {
	t.Helper()
	private := taskstest.Open(t)
	svc := tasks.NewService(private.DB, "customer", time.Now)
	svc.SetReader(private.Reader())
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	if _, err := svc.CreateQueue(t.Context(), tasks.CustomerActor("customer"), tasks.CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	m := tasksmodule.New(tasksmodule.Config{Version: "1", Control: svc})
	manifest, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	reg := dispatch.New()
	if err := reg.RegisterGroup("workflow", "Workflow images"); err != nil {
		t.Fatal(err)
	}
	backend := gateway.NewHandlerBackend(func(name string) (http.Handler, bool) { return m.Handler(), name == tasksmodule.Name })
	gw := gateway.New(reg, backend, func() string { return "user:customer" }, nil, nil)
	if err := gw.Activate(manifest); err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(reg, &dispatch.Ctx{Log: slog.New(slog.DiscardHandler)})
	srv.SetGateway(gw)
	body := `{"agents":["` + name + `"],"revision":0,"idempotency_key":"r"}`
	if len(body) != 1<<20 {
		t.Fatalf("operator body %d bytes", len(body))
	}
	req := httptest.NewRequest("PATCH", "/api/task-queues/OPS/pools/workers", strings.NewReader(body))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	var pool tasks.AgentPool
	raw := checkReferenceReply(t, w, 200, "")
	if json.Unmarshal(raw, &pool) != nil || !slices.Equal(pool.Agents, []string{name}) {
		t.Fatal("operator member changed")
	}
}

func TestAgentReferenceBytes(t *testing.T) {
	t.Parallel()
	f := newReferenceFixture(t)
	first := f.agent(t, strings.Repeat("a", 1_048_526))
	bindLongMember(t, f.st, first.Name)
	v := f.patch(t, emptyPatch)
	body := holdJSON(t, v, first)
	if len(body) != 1_048_655 {
		t.Fatalf("full version patch %d bytes", len(body))
	}
	v = f.patch(t, body)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, referenceRequest("GET", "", f.token, ""))
	if w.Code != 200 || w.Body.Len() != 1_048_680 {
		t.Fatalf("single member GET: %d, %d bytes", w.Code, w.Body.Len())
	}
	second := f.agent(t, strings.Repeat("b", 1_048_526))
	v = f.patch(t, holdJSON(t, v, second))
	f.page(t, "", v, 2, first)
	f.page(t, "?offset=1&version="+v, v, 2, second)

	// A single pair can fit a patch but leave too little room for a later page.
	large := modproto.AgentReference{Name: strings.Repeat("c", 2_096_981), Incarnation: first.Incarnation}
	body = holdJSON(t, v, large)
	if len(body) >= 2<<20 {
		t.Fatal("test pair should fit in a patch")
	}
	f.call(t, "PATCH", "", body, 413, "too_large")
	body = holdJSON(t, v, first)
	body += strings.Repeat(" ", (2<<20)-len(body))
	for _, chunked := range []bool{false, true} {
		req := referenceRequest("PATCH", "", f.token, body+" ")
		if chunked {
			req.ContentLength = -1
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)
		checkReferenceReply(t, w, 413, "too_large")
	}
	f.patch(t, body)

	// A corrupted first row must fail the page instead of returning an empty
	// success or skipping ahead to a pair that fits.
	bad := f.agent(t, strings.Repeat("0", 2<<20))
	if _, err := f.st.DB.Exec("INSERT INTO module_agent_references(module, agent) VALUES ('pools', ?)", bad.Name); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "", "", 500, "internal")
}

func TestAgentReferenceClientRoundTrip(t *testing.T) {
	t.Parallel()
	f := newReferenceFixture(t)
	c := moduleapitest.Serve(t, f.handler, f.token)
	ctx := t.Context()
	before, err := c.AgentReferences(ctx)
	if err != nil || before.Version != "0" || before.Total != 0 || before.References == nil {
		t.Fatalf("initial set = %+v, %v", before, err)
	}
	pair := f.agent(t, "example")
	req := modproto.AgentReferencePatch{Version: before.Version, Hold: []modproto.AgentReference{pair}}
	ack, err := c.PatchAgentReferences(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.AgentReferences(ctx)
	if err != nil || got.Version != ack.Version || got.Total != 1 || !slices.Equal(got.References, req.Hold) {
		t.Fatalf("after hold = %+v, %v", got, err)
	}
	req.Release, req.Hold = req.Hold, nil
	var ce *modkit.CoreError
	if _, err := c.PatchAgentReferences(ctx, req); !errors.As(err, &ce) || ce.Status != 409 || ce.Code != modproto.CodeReferenceConflict {
		t.Fatalf("stale release = %v", err)
	}
	req.Version = ack.Version
	released, err := c.PatchAgentReferences(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	after, err := c.AgentReferences(ctx)
	if err != nil || after.Version != released.Version || after.Total != 0 || after.References == nil {
		t.Fatalf("after release = %+v, %v", after, err)
	}
}
