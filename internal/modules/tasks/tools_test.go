package tasksmodule

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/internal/agentapi"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/tasks"
)

// toolRequest builds a request of the agent route as the gateway forwards it
// from the tools socket of agent (no agent header when agent is empty).
func toolRequest(action, agent, iteration string, body io.Reader) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/tools/tasks/"+action, body)
	if agent != "" {
		req.Header.Set(modproto.HeaderCaller, "agent")
		req.Header.Set(modproto.HeaderPrincipal, "agent:"+agent)
		req.Header.Set(modproto.HeaderAgent, agent)
	}
	if iteration != "" {
		req.Header.Set(modproto.HeaderIteration, iteration)
	}
	return req
}

func tool(t *testing.T, h http.Handler, action, agent string, body map[string]any) (int, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, toolRequest(action, agent, "", bytes.NewReader(raw)))
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v in %s", action, err, rec.Body)
	}
	return rec.Code, out
}

func TestToolActionRunsAsTheAgentOfTheHeader(t *testing.T) {
	t.Parallel()
	svc := newService(t)
	if _, err := svc.CreateQueue(context.Background(), tasks.CustomerActor("customer"),
		tasks.CreateQueueInput{Prefix: "AG", Name: "Agents", Owners: []string{"alice"}}); err != nil {
		t.Fatal(err)
	}
	h := New(Config{Version: "0.200.0", Control: svc}).Handler()
	code, out := tool(t, h, "create", "alice", map[string]any{"queue": "AG", "title": "work", "assignee": "alice"})
	task, _ := out["result"].(map[string]any)
	if code != http.StatusOK || task["author"] != "agent:alice" {
		t.Fatalf("create = %d %v", code, out)
	}
	code, out = tool(t, h, "mine", "alice", map[string]any{})
	page, _ := out["result"].(map[string]any)
	items, _ := page["tasks"].([]any)
	if code != http.StatusOK || len(items) != 1 || items[0].(map[string]any)["key"] != task["key"] {
		t.Fatalf("mine = %d %v", code, out)
	}
}

// recordingControl is a Control whose AgentAction records its arguments.
type recordingControl struct {
	Control
	mu     sync.Mutex
	ctx    context.Context
	actor  tasks.Actor
	action string
	body   map[string]any
	err    error
}

func (c *recordingControl) AgentAction(ctx context.Context, actor tasks.Actor, action string, body map[string]any) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ctx, c.actor, c.action, c.body = ctx, actor, action, body
	if c.err != nil {
		return nil, c.err
	}
	return map[string]any{"done": action}, nil
}

func TestToolActionDropsIdentityFieldsFromTheBody(t *testing.T) {
	t.Parallel()
	forged := `{"key":"AG-1","body":"hi","author":"user:forged","actor":"user:forged","customer":"user:forged",` +
		`"principal_identity":"user:forged","iteration":"forged","iteration_id":"forged","principal":"user:customer"}`
	for _, tc := range []struct {
		action, iteration string
		want              map[string]any
	}{
		{"comment", "iter-7", map[string]any{"key": "AG-1", "body": "hi", "iteration_id": "iter-7"}},
		{"ask", "iter-8", map[string]any{"key": "AG-1", "body": "hi", "iteration_id": "iter-8", "principal": "user:customer"}},
		// Without an iteration header the id is empty, as the daemon set it
		// for an agent between iterations.
		{"comment", "", map[string]any{"key": "AG-1", "body": "hi", "iteration_id": ""}},
	} {
		ctl := &recordingControl{}
		h := New(Config{Version: "0.200.0", Control: ctl}).Handler()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, toolRequest(tc.action, "alice", tc.iteration, strings.NewReader(forged)))
		if rec.Code != http.StatusOK || rec.Body.String() != `{"ok":true,"result":{"done":"`+tc.action+`"}}`+"\n" {
			t.Fatalf("%s: %d %s", tc.action, rec.Code, rec.Body)
		}
		if ctl.actor != tasks.AgentActor("alice") || ctl.action != tc.action || !reflect.DeepEqual(ctl.body, tc.want) {
			t.Errorf("%s: actor %+v action %q body %v, want %v", tc.action, ctl.actor, ctl.action, ctl.body, tc.want)
		}
	}
}

func TestToolActionOutlivesTheCaller(t *testing.T) {
	t.Parallel()
	ctl := &recordingControl{}
	h := New(Config{Version: "0.200.0", Control: ctl}).Handler()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, toolRequest("mine", "alice", "", strings.NewReader(`{}`)).WithContext(ctx))
	// The daemon ran the action with context.Background(): a caller that
	// goes away does not cancel a half-done task change.
	if rec.Code != http.StatusOK || ctl.ctx == nil || ctl.ctx.Err() != nil {
		t.Fatalf("%d %s, action context %v", rec.Code, rec.Body, ctl.ctx)
	}
}

// coreToolHandler is the tools socket handler of the daemon for agent alice
// with the action bound as internal/loop binds it: the current iteration
// into the body, then AgentAction as the agent.
func coreToolHandler(ctl Control, iteration string, log *slog.Logger) http.Handler {
	return agentapi.NewServer(agentapi.Deps{
		Agent: "alice", Plugins: []string{"tasks"}, Log: log,
		TaskAction: func(action string, body map[string]any) (any, error) {
			body["iteration_id"] = iteration
			return ctl.AgentAction(context.Background(), tasks.AgentActor("alice"), action, body)
		},
	}).Handler()
}

type bodyCase struct {
	name, action string
	body         func() io.Reader
}

func errorEnvelopeCases() []bodyCase {
	big := `{"title":"` + strings.Repeat("x", 1<<20) + `"}`
	return []bodyCase{
		{"unknown action", "fly", func() io.Reader { return strings.NewReader(`{}`) }},
		{"too large", "create", func() io.Reader { return strings.NewReader(big) }},
		// Without a Content-Length the limit is found while reading.
		{"too large streamed", "create", func() io.Reader { return io.MultiReader(strings.NewReader(big)) }},
		{"bad json", "create", func() io.Reader { return strings.NewReader(`{"title":`) }},
		{"not an object", "create", func() io.Reader { return strings.NewReader(`[1]`) }},
		{"empty body", "mine", func() io.Reader { return strings.NewReader(``) }},
		{"task error", "show", func() io.Reader { return strings.NewReader(`{"key":"NOPE-1"}`) }},
		{"success", "mine", func() io.Reader { return strings.NewReader(`{}`) }},
	}
}

func TestToolActionErrorsMatchTheCoreEnvelope(t *testing.T) {
	t.Parallel()
	svc := newService(t)
	module := New(Config{Version: "0.200.0", Control: svc}).Handler()
	core := coreToolHandler(svc, "iter-1", nil)
	for _, tc := range errorEnvelopeCases() {
		got, want := httptest.NewRecorder(), httptest.NewRecorder()
		module.ServeHTTP(got, toolRequest(tc.action, "alice", "iter-1", tc.body()))
		core.ServeHTTP(want, httptest.NewRequest(http.MethodPost, "/tools/tasks/"+tc.action, tc.body()))
		if got.Code != want.Code || got.Body.String() != want.Body.String() ||
			got.Header().Get("Content-Type") != want.Header().Get("Content-Type") {
			t.Errorf("%s: module %d %s, core %d %s", tc.name, got.Code, got.Body, want.Code, want.Body)
		}
	}
}

func TestToolActionDetailsAndInternalErrorsMatchTheCore(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		&tasks.Error{Status: http.StatusConflict, Code: "workflow_managed", Msg: "managed",
			Data: map[string]any{"status": "develop", "outcomes": []string{"ready"}}},
		errors.New("disk on fire"),
	} {
		var moduleLog, coreLog bytes.Buffer
		ctl := &recordingControl{err: err}
		module := New(Config{Version: "0.200.0", Control: ctl, Log: slog.New(slog.NewTextHandler(&moduleLog, nil))}).Handler()
		core := coreToolHandler(ctl, "", slog.New(slog.NewTextHandler(&coreLog, nil)))
		got, want := httptest.NewRecorder(), httptest.NewRecorder()
		module.ServeHTTP(got, toolRequest("done", "alice", "", strings.NewReader(`{"key":"DEV-1"}`)))
		core.ServeHTTP(want, httptest.NewRequest(http.MethodPost, "/tools/tasks/done", strings.NewReader(`{"key":"DEV-1"}`)))
		if got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("%v: module %d %s, core %d %s", err, got.Code, got.Body, want.Code, want.Body)
		}
		const scope = `scope="agent alice POST /tools/tasks/done"`
		if strings.Contains(coreLog.String(), scope) != strings.Contains(moduleLog.String(), scope) ||
			strings.Contains(coreLog.String(), "disk on fire") != strings.Contains(moduleLog.String(), "disk on fire") {
			t.Errorf("%v: module log %q, core log %q", err, moduleLog.String(), coreLog.String())
		}
	}
}

func TestToolActionRequiresTheAgentHeader(t *testing.T) {
	t.Parallel()
	ctl := &recordingControl{}
	rec := httptest.NewRecorder()
	New(Config{Version: "0.200.0", Control: ctl}).Handler().ServeHTTP(rec, toolRequest("mine", "", "", strings.NewReader(`{}`)))
	want := `{"error":{"code":"forbidden","message":"agent identity required"},"ok":false}` + "\n"
	if rec.Code != http.StatusForbidden || rec.Body.String() != want || ctl.action != "" {
		t.Fatalf("%d %s, action %q", rec.Code, rec.Body, ctl.action)
	}
}

func TestToolActionWithoutControlIsUnavailable(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	New(Config{Version: "0.200.0"}).Handler().ServeHTTP(rec, toolRequest("mine", "alice", "", strings.NewReader(`{}`)))
	want := `{"error":{"code":"module_unavailable","message":"module tasks is unavailable"},"ok":false}` + "\n"
	if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != want {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// A literal null body is no arguments. The daemon's handler decoded it into a
// nil map and then panicked on setting the iteration id.
func TestToolActionTakesANullBodyAsEmpty(t *testing.T) {
	t.Parallel()
	ctl := &recordingControl{}
	rec := httptest.NewRecorder()
	New(Config{Version: "0.200.0", Control: ctl}).Handler().ServeHTTP(rec, toolRequest("mine", "alice", "iter-1", strings.NewReader(`null`)))
	if rec.Code != http.StatusOK || !reflect.DeepEqual(ctl.body, map[string]any{"iteration_id": "iter-1"}) {
		t.Fatalf("%d %s, body %v", rec.Code, rec.Body, ctl.body)
	}
}
