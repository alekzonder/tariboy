package commands

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/aiproxy"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/mail/storedir"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/shim"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/groupstest"
	"github.com/alekzonder/tariboy/sdk/protocol"
)

type fakeControl struct {
	agents        *agent.Store
	ran           dispatch.RunSpec
	stopped       string
	removed       string
	removeMode    store.RemoveMode
	removeErr     error
	reprovisioned string
	reprovImage   string
	itemsSent     []shim.KeyItem
	extendResult  dispatch.IterationTimeoutExtension
	extendErr     error
	extendName    string
	extendID      string
	live          string // LiveState return; defaults to "idle"
	liveByName    int    // LiveState calls, which read the agent row again
	reason        string // LiveStatusOf reason with live
	liveOf        int    // LiveStatusOf calls outside LiveStatuses
	liveLists     int    // LiveStatuses calls
	refreshed     []string
	goalRefreshed []string
}

func (f *fakeControl) Run(s dispatch.RunSpec) (string, error) {
	f.ran = s
	name := s.Name
	if name == "" {
		name = "gen-name"
	}
	return name, nil
}
func (f *fakeControl) Start(string) error   { return nil }
func (f *fakeControl) Stop(n string) error  { f.stopped = n; return nil }
func (f *fakeControl) Restart(string) error { return nil }
func (f *fakeControl) Kill(string) error    { return nil }
func (f *fakeControl) Remove(n string, _ bool, mode store.RemoveMode) error {
	f.removed = n
	f.removeMode = mode
	return f.removeErr
}
func (f *fakeControl) Reprovision(n, img string) error {
	f.reprovisioned = n
	f.reprovImage = img
	return nil
}
func (f *fakeControl) Exec(string, string) (string, error) { return "queued", nil }
func (f *fakeControl) LiveState(string) (string, error) {
	f.liveByName++
	if f.live != "" {
		return f.live, nil
	}
	return "idle", nil
}
func (f *fakeControl) LiveStatusOf(agent.Agent) dispatch.LiveStatus {
	f.liveOf++
	if f.live != "" {
		return dispatch.LiveStatus{State: f.live, Reason: f.reason}
	}
	return dispatch.LiveStatus{State: "idle"}
}
func (f *fakeControl) LiveStatuses(agents []agent.Agent) []dispatch.LiveStatus {
	f.liveLists++
	out := make([]dispatch.LiveStatus, len(agents))
	for i, a := range agents {
		out[i] = f.LiveStatusOf(a)
	}
	f.liveOf -= len(agents)
	return out
}
func (f *fakeControl) Screen(string) (string, error) { return "", nil }
func (f *fakeControl) SendKeys(string, string) error { return nil }
func (f *fakeControl) SendKeysItems(_ string, items []shim.KeyItem) error {
	f.itemsSent = items
	return nil
}
func (f *fakeControl) Attach(string, int, int) (net.Conn, error) {
	return nil, errors.New("no session")
}
func (f *fakeControl) Resize(string, int, int) error { return nil }
func (f *fakeControl) ExtendIterationTimeout(name, id string) (dispatch.IterationTimeoutExtension, error) {
	f.extendName, f.extendID = name, id
	return f.extendResult, f.extendErr
}
func (f *fakeControl) RefreshLoopConfig(name string) { f.refreshed = append(f.refreshed, name) }
func (f *fakeControl) RefreshGoalConfig(name string) { f.goalRefreshed = append(f.goalRefreshed, name) }

func ctxWithStore(t *testing.T) (*dispatch.Ctx, *agent.Store, *fakeControl) {
	t.Helper()
	s := storetest.Open(t)
	as := agent.NewStore(s)
	fc := &fakeControl{agents: as}
	return &dispatch.Ctx{Store: s, Mail: mail.New(s, time.Now, storedir.New(s, "customer")), Control: fc, BaseDir: t.TempDir()}, as, fc
}

// h returns the command's handler behind registry.Call, so a test sees
// the same argument binding as the daemon.
func h(t *testing.T, path string) func(*dispatch.Ctx, registry.Params) (any, error) {
	t.Helper()
	return cmdHandler(t, path)
}

func TestAgentRunAndPs(t *testing.T) {
	t.Parallel()
	c, as, fc := ctxWithStore(t)
	res, err := h(t, "agent.run")(c, registry.Params{
		"image": "basic:latest", "name": "smoke", "harness": "stub",
		"env": "A=1,B=2", "capabilities": "context,status", "interactive": false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.(AgentRunResult).Name != "smoke" {
		t.Fatalf("run result: %v", res)
	}
	if fc.ran.Env["A"] != "1" || len(fc.ran.Capabilities) != 2 {
		t.Fatalf("spec not parsed: %+v", fc.ran)
	}
	// seed for ps
	as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest", HarnessType: "stub", Interactive: true})
	ps, err := h(t, "agent.ps")(c, registry.Params{})
	if err != nil || ps.(AgentListResult).Count != 1 {
		t.Fatalf("ps: %v err=%v", ps, err)
	}
	rows := ps.(AgentListResult).Agents
	if len(rows) != 1 || !rows[0].Interactive {
		t.Fatalf("ps rows missing interactive=true: %#v", rows)
	}
}

func TestAgentRunDefaultsMessageQueueToOneHundred(t *testing.T) {
	t.Parallel()
	c, _, fc := ctxWithStore(t)
	if _, err := h(t, "agent.run")(c, registry.Params{"image": "basic:latest", "name": "worker"}); err != nil {
		t.Fatal(err)
	}
	if fc.ran.MessagesBatch != 10 || fc.ran.MessagesMaxQueue != 100 {
		t.Fatalf("message defaults = %d/%d, want 10/100", fc.ran.MessagesBatch, fc.ran.MessagesMaxQueue)
	}
	if fc.ran.AIStallTimeoutS != 1800 {
		t.Fatalf("AI stall timeout default = %d, want 1800", fc.ran.AIStallTimeoutS)
	}
}

// Catches the create handler dropping a clone field or lossy reparsing of
// structured HTTP environment/capability values before they reach the manager.
func TestAgentRunMapsCompleteConfiguration(t *testing.T) {
	t.Parallel()
	c, _, fc := ctxWithStore(t)
	cwd := t.TempDir()
	_, err := h(t, "agent.run")(c, registry.Params{
		"image": "basic:latest", "name": "clone", "cwd": cwd,
		"harness": "codex", "model": "gpt-5", "effort": "high",
		"interactive": true,
		"interval_s":  float64(12), "timeout_s": float64(34), "hard_timeout_s": float64(56),
		"on_timeout": "stop", "on_error": "restart", "max_idle_iterations": float64(7),
		"ai_stall_timeout_s": float64(420),
		"user_prompt":        "keep commas, equals=a=b, and\nnewlines",
		"env":                map[string]any{"CSV": "a,b", "EQ": "a=b", "LINES": "one\ntwo"},
		"capabilities":       []any{"context", "custom"},
		"messages_batch":     float64(8), "messages_max_queue": float64(900),
		"group": "reviewers", "alias": "Clone", "notes": "all fields", "color": "#123ABC",
	})
	if err != nil {
		t.Fatal(err)
	}
	goalEnabled := true
	want := dispatch.RunSpec{
		ImageRef: "basic:latest", Name: "clone", Cwd: cwd,
		Harness: "codex", Model: "gpt-5", Effort: "high", Interactive: true,
		Env:          map[string]string{"CSV": "a,b", "EQ": "a=b", "LINES": "one\ntwo"},
		Capabilities: []string{"context", "custom"},
		IntervalS:    12, TimeoutS: 34, HardTimeoutS: 56,
		OnTimeout: "stop", OnError: "restart", MaxIdleIterations: 7, AIStallTimeoutS: 420,
		UserPrompt:    "keep commas, equals=a=b, and\nnewlines",
		MessagesBatch: 8, MessagesMaxQueue: 900,
		GoalEnabled: &goalEnabled, GoalWaitCustomerTimeoutS: 300, GoalDeliveryCooldownS: 60,
		Group: "reviewers", Alias: "Clone", Notes: "all fields", Color: "#123abc",
	}
	if !reflect.DeepEqual(fc.ran, want) {
		t.Fatalf("RunSpec mismatch:\nwant: %#v\n got: %#v", want, fc.ran)
	}
}

// Catches the create surface accepting Goal settings without carrying them to
// the manager or returning the canonical create projection.
func TestAgentGoalSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	c, _, fc := ctxWithStore(t)
	result, err := h(t, "agent.run")(c, registry.Params{
		"image": "basic:latest", "name": "worker",
		"goal_enabled": false, "goal_wait_customer_timeout_s": float64(120),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := result.(AgentRunResult)
	if got.GoalEnabled || got.GoalWaitCustomerTimeoutS != 120 {
		t.Fatalf("create result = %#v", got)
	}
	if fc.ran.GoalEnabled == nil || *fc.ran.GoalEnabled || fc.ran.GoalWaitCustomerTimeoutS != 120 {
		t.Fatalf("RunSpec did not carry Goal settings: %#v", fc.ran)
	}
}

// Catches agent.run creating a non-interactive agent when interactive is
// omitted: new agents default to interactive unless explicitly disabled.
func TestAgentRunInteractiveDefaultsTrue(t *testing.T) {
	t.Parallel()
	c, _, fc := ctxWithStore(t)
	if _, err := h(t, "agent.run")(c, registry.Params{"image": "basic:latest", "name": "worker"}); err != nil {
		t.Fatal(err)
	}
	if !fc.ran.Interactive {
		t.Fatal("omitted interactive created a non-interactive agent")
	}
	if _, err := h(t, "agent.run")(c, registry.Params{"image": "basic:latest", "name": "worker2", "interactive": false}); err != nil {
		t.Fatal(err)
	}
	if fc.ran.Interactive {
		t.Fatal("explicit interactive=false was ignored")
	}
	_, err := h(t, "agent.run")(c, registry.Params{"image": "basic:latest", "name": "worker3", "interactive": "yes"})
	if !isCode(err, "invalid_param") {
		t.Fatalf("non-boolean interactive err = %v", err)
	}
}

func TestAgentViewReportsDerivedAIStallReason(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	a := agent.Agent{Name: "worker", AIStallTimeoutS: 300}
	got, err := agentView(c, a, dispatch.LiveStatus{State: "error"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ErrorReason != "agent stalled - no AI-proxy requests for 300 seconds" {
		t.Fatalf("derived error reason = %q", got.ErrorReason)
	}

	a.ErrorReason = "halted: boom"
	got, err = agentView(c, a, dispatch.LiveStatus{State: "error"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ErrorReason != "halted: boom" {
		t.Fatalf("persisted error reason = %q", got.ErrorReason)
	}
}

// A stalled iteration that waits for an agent command is running with a
// state reason in every agent reader, and has no derived error reason.
func TestAgentReadersReportStateReason(t *testing.T) {
	t.Parallel()
	c, as, fc := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", HarnessType: "stub", Enabled: true, AIStallTimeoutS: 300}); err != nil {
		t.Fatal(err)
	}
	fc.live, fc.reason = "running", "waiting for agent command"
	results := map[string]any{}
	for _, path := range []string{"agent.inspect", "agent.ps", "agent.status.show"} {
		res, err := h(t, path)(c, registry.Params{"name": "worker"})
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		results[path] = res
	}
	halts := map[string]AgentHalt{
		"agent.inspect": results["agent.inspect"].(AgentView).AgentHalt,
		"agent.ps":      results["agent.ps"].(AgentListResult).Agents[0].AgentHalt,
		"agent.status":  results["agent.status.show"].(AgentStatus).AgentHalt,
	}
	for path, halt := range halts {
		if halt.StateReason != "waiting for agent command" || halt.ErrorReason != "" {
			t.Errorf("%s halt = %+v; want the state reason and no error reason", path, halt)
		}
	}
	if fc.liveByName != 0 {
		t.Fatalf("readers read the agent row again through LiveState %d times", fc.liveByName)
	}
	data, _ := json.Marshal(results["agent.inspect"])
	if !strings.Contains(string(data), `"state_reason":"waiting for agent command"`) {
		t.Fatalf("agent.inspect JSON lacks state_reason: %s", data)
	}

	fc.live, fc.reason = "error", ""
	res, err := h(t, "agent.inspect")(c, registry.Params{"name": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if v := res.(AgentView); v.StateReason != "" || v.ErrorReason != "agent stalled - no AI-proxy requests for 300 seconds" {
		t.Fatalf("stalled agent without a command = %+v", v.AgentHalt)
	}
	if data, _ := json.Marshal(res); strings.Contains(string(data), "state_reason") {
		t.Fatalf("state_reason present without a reason: %s", data)
	}
}

// Catches Goal updates bypassing Store.Update (which owns sticky-key clearing)
// or failing to use the existing configuration refresh/goal signal hook.
func TestAgentGoalSettingsUpdateClearsCurrentKeyAndSignals(t *testing.T) {
	t.Parallel()
	c, agents, fc := ctxWithStore(t)
	if err := agents.Create(agent.Agent{Name: "worker", GoalEnabled: true, GoalWaitCustomerTimeoutS: 300}); err != nil {
		t.Fatal(err)
	}
	if err := agents.SetCurrentGoal("worker", "TARI-43"); err != nil {
		t.Fatal(err)
	}

	result, err := h(t, "agent.goal-enabled")(c, registry.Params{"name": "worker", "enabled": false})
	if err != nil {
		t.Fatal(err)
	}
	got := result.(AgentGoalSettings)
	if got.GoalEnabled || got.GoalWaitCustomerTimeoutS != 300 {
		t.Fatalf("update result = %#v", got)
	}
	if data, _ := json.Marshal(got); strings.Contains(string(data), "current_goal_task_key") {
		t.Fatalf("update exposed daemon-owned key: %s", data)
	}
	stored, err := agents.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	if stored.GoalEnabled || stored.CurrentGoalTaskKey != "" {
		t.Fatalf("disabled Goal = %#v", stored)
	}
	if len(fc.refreshed) != 0 {
		t.Fatalf("goal-enabled used the generic refresh = %v; want RefreshGoalConfig only", fc.refreshed)
	}
	if !reflect.DeepEqual(fc.goalRefreshed, []string{"worker"}) {
		t.Fatalf("goal refreshes = %v; want RefreshGoalConfig for the changed value", fc.goalRefreshed)
	}
	// An unchanged value still uses RefreshGoalConfig (and writes no event,
	// which the agent store test pins): the wake is the same.
	if _, err := h(t, "agent.goal-enabled")(c, registry.Params{"name": "worker", "enabled": false}); err != nil {
		t.Fatal(err)
	}
	if len(fc.goalRefreshed) != 2 || len(fc.refreshed) != 0 {
		t.Fatalf("unchanged goal-enabled: goal=%v generic=%v; want a second goal refresh only", fc.goalRefreshed, fc.refreshed)
	}

	if _, err := h(t, "agent.goal-wait-customer-timeout")(c, registry.Params{"name": "worker", "seconds": float64(120)}); err != nil {
		t.Fatal(err)
	}
	stored, err = agents.Get("worker")
	if err != nil || stored.GoalWaitCustomerTimeoutS != 120 {
		t.Fatalf("stored timeout = %#v err=%v", stored, err)
	}
	if len(fc.refreshed) != 1 {
		t.Fatalf("configuration refreshes = %v; want the generic refresh for other settings", fc.refreshed)
	}
	if _, err := h(t, "agent.goal-delivery-cooldown")(c, registry.Params{"name": "worker", "seconds": float64(120)}); err != nil {
		t.Fatal(err)
	}
	stored, err = agents.Get("worker")
	if err != nil || stored.GoalDeliveryCooldownS != 120 {
		t.Fatalf("stored cooldown = %#v err=%v", stored, err)
	}
	if len(fc.refreshed) != 2 {
		t.Fatalf("configuration refreshes = %v", fc.refreshed)
	}

	for params, code := range map[float64]string{0: "bad_goal_wait_customer_timeout", 1.5: "invalid_param"} {
		if _, err := h(t, "agent.goal-wait-customer-timeout")(c, registry.Params{"name": "worker", "seconds": params}); !isCode(err, code) {
			t.Fatalf("invalid timeout error = %v", err)
		}
	}
	if _, err := h(t, "agent.goal-wait-customer-timeout")(c, registry.Params{"name": "worker"}); !isCode(err, "missing_param") {
		t.Fatalf("missing timeout error = %v", err)
	}
	if len(fc.refreshed) != 2 {
		t.Fatalf("rejected update signaled Goal: %v", fc.refreshed)
	}
}

// Catches inspect/list omitting either editable Goal setting or the read-only
// daemon-owned sticky key.
func TestAgentGoalSettingsInspectAndListProjection(t *testing.T) {
	t.Parallel()
	c, agents, _ := ctxWithStore(t)
	if err := agents.Create(agent.Agent{Name: "worker", GoalEnabled: true, GoalWaitCustomerTimeoutS: 120}); err != nil {
		t.Fatal(err)
	}
	if err := agents.SetCurrentGoal("worker", "TARI-43"); err != nil {
		t.Fatal(err)
	}
	inspect, err := h(t, "agent.inspect")(c, registry.Params{"name": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	ps, err := h(t, "agent.ps")(c, registry.Params{})
	view, row := inspect.(AgentView), mustAgentRows(t, ps, err)[0]
	for _, got := range []AgentGoalSettings{
		{GoalEnabled: view.GoalEnabled, GoalWaitCustomerTimeoutS: view.GoalWaitCustomerTimeoutS},
		{GoalEnabled: row.GoalEnabled, GoalWaitCustomerTimeoutS: row.GoalWaitCustomerTimeoutS},
	} {
		if !got.GoalEnabled || got.GoalWaitCustomerTimeoutS != 120 {
			t.Fatalf("Goal projection = %#v", got)
		}
	}
	if view.CurrentGoalTaskKey != "TARI-43" || row.CurrentGoalTaskKey != "TARI-43" || view.AIStallTimeoutS != 1800 || row.AIStallTimeoutS != 1800 {
		t.Fatalf("Goal projection = %#v / %#v", view, row)
	}
}

func mustAgentRows(t *testing.T, value any, err error) []AgentRow {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return value.(AgentListResult).Agents
}

// Each case catches a malformed clone request reaching provisioning or
// persistence instead of failing at the agent.run boundary with a stable code.
func TestAgentRunRejectsInvalidCompleteConfiguration(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		key   string
		value any
		extra registry.Params
		code  string
	}{
		{name: "negative interval", key: "interval_s", value: float64(-1), code: "bad_interval"},
		{name: "fractional interval", key: "interval_s", value: 1.5, code: "invalid_param"},
		{name: "negative timeout", key: "timeout_s", value: float64(-1), code: "bad_timeout"},
		{name: "negative hard timeout", key: "hard_timeout_s", value: float64(-1), code: "bad_hard_timeout"},
		{name: "negative idle limit", key: "max_idle_iterations", value: float64(-1), code: "bad_max_idle"},
		{name: "zero AI stall timeout", key: "ai_stall_timeout_s", value: float64(0), code: "bad_ai_stall_timeout"},
		{name: "zero message batch", key: "messages_batch", value: float64(0), code: "bad_messages_batch"},
		{name: "zero message queue", key: "messages_max_queue", value: float64(0), code: "bad_messages_max_queue"},
		{name: "timeout policy", key: "on_timeout", value: "continue", code: "bad_on_timeout"},
		{name: "error policy", key: "on_error", value: "continue", code: "bad_on_error"},
		{name: "color", key: "color", value: "#12345g", code: "bad_color"},
		{name: "environment value", key: "env", value: map[string]any{"COUNT": float64(3)}, code: "bad_env"},
		{name: "capability value", key: "capabilities", value: []any{"context", float64(3)}, code: "bad_capabilities"},
		{name: "unknown override", key: "requirements", value: []any{"context"}, code: "invalid_param"},
		{name: "ambiguous override", key: "requirements", value: nil, extra: registry.Params{"capabilities": "context"}, code: "invalid_param"},
		{name: "ambiguous timeout", key: "timeout", value: "1m", extra: registry.Params{"timeout_s": float64(60)}, code: "ambiguous_timeout"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _, fc := ctxWithStore(t)
			params := registry.Params{"image": "basic:latest", tc.key: tc.value}
			for key, value := range tc.extra {
				params[key] = value
			}
			_, err := h(t, "agent.run")(c, params)
			if !isCode(err, tc.code) {
				t.Fatalf("error = %#v, want UserError code %q", err, tc.code)
			}
			if fc.ran.ImageRef != "" {
				t.Fatalf("Control.Run called for invalid request: %#v", fc.ran)
			}
		})
	}
}

// Catches generated OpenAPI advertising the legacy comma strings after the
// HTTP create route learned lossless object/array inputs.
func TestAgentRunDeclaresStructuredHTTPInputs(t *testing.T) {
	t.Parallel()
	args := map[string]registry.Arg{}
	for _, arg := range agentRun().Args {
		args[arg.Name] = arg
	}
	for _, name := range []string{"env", "capabilities"} {
		oneOf, ok := args[name].Schema["oneOf"].([]any)
		if !ok || len(oneOf) != 2 {
			t.Fatalf("%s schema = %#v, want two-form oneOf", name, args[name].Schema)
		}
	}
	envObject := args["env"].Schema["oneOf"].([]any)[1].(map[string]any)
	if envObject["type"] != "object" || envObject["additionalProperties"].(map[string]any)["type"] != "string" {
		t.Fatalf("env object schema = %#v", envObject)
	}
	capabilityArray := args["capabilities"].Schema["oneOf"].([]any)[1].(map[string]any)
	if capabilityArray["type"] != "array" || capabilityArray["items"].(map[string]any)["type"] != "string" {
		t.Fatalf("capabilities array schema = %#v", capabilityArray)
	}
	for _, name := range []string{"interval_s", "timeout_s", "hard_timeout_s", "max_idle_iterations", "messages_batch", "messages_max_queue"} {
		if args[name].Type != registry.Int {
			t.Fatalf("%s type = %q, want int", name, args[name].Type)
		}
	}
}

func TestAgentStatusIncludesActiveIterationDeadlines(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := as.CreateIteration(agent.Iteration{ID: "smoke-1", Agent: "smoke", Status: "running", StartedAt: "2026-07-14T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)
	if err := as.InitializeIterationTimeout("smoke-1", 60, 120, now); err != nil {
		t.Fatal(err)
	}
	soft := store.FormatTime(now.Add(time.Minute))
	res, err := h(t, "agent.status.show")(c, registry.Params{"name": "smoke"})
	if err != nil {
		t.Fatal(err)
	}
	out := res.(AgentStatus)
	active := out.ActiveIteration
	if active == nil || active.ID != "smoke-1" || active.EffectiveDeadline != soft || active.TimeoutPeriodS == nil || *active.TimeoutPeriodS != 60 || out.ServerNow == "" {
		t.Fatalf("status = %#v", out)
	}
}

func TestAgentStatusShowsUsageLimitOfRunningIteration(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	if err := as.CreateIteration(agent.Iteration{ID: "smoke-1", Agent: "smoke", Status: "done", StartedAt: "2026-07-14T09:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := as.CreateIteration(agent.Iteration{ID: "smoke-2", Agent: "smoke", Status: "running", StartedAt: "2026-07-14T10:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	usage := aiproxy.NewStore(c.Store, nil)
	insert := func(id, ts, iteration, status string) {
		t.Helper()
		if err := usage.Insert(aiproxy.AIRequest{ID: id, TS: ts, Agent: "smoke", Iteration: iteration, Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	limitedSince := func() string {
		t.Helper()
		res, err := h(t, "agent.status.show")(c, registry.Params{"name": "smoke"})
		if err != nil {
			t.Fatal(err)
		}
		return res.(AgentStatus).ActiveIteration.RateLimitedSince
	}
	insert("air-1", "2026-07-14T09:30:00Z", "smoke-1", "rate_limited")
	if got := limitedSince(); got != "" {
		t.Fatalf("a limit of an earlier iteration shows: %q", got)
	}
	insert("air-2", "2026-07-14T10:01:00Z", "smoke-2", "ok")
	insert("air-3", "2026-07-14T10:02:00Z", "smoke-2", "rate_limited")
	if got, want := limitedSince(), store.FormatTime(time.Date(2026, 7, 14, 10, 2, 0, 0, time.UTC)); got != want {
		t.Fatalf("rate_limited_since = %q, want the time of the 429", got)
	}
	insert("air-4", "2026-07-14T11:20:00Z", "smoke-2", "ok")
	if got := limitedSince(); got != "" {
		t.Fatalf("a later successful request must clear the limit, got %q", got)
	}
}

func TestAgentStatusIncludesMessageQueueSaturation(t *testing.T) {
	t.Parallel()
	c, agents, _ := ctxWithStore(t)
	if err := agents.Create(agent.Agent{Name: "worker", ImageRef: "basic:latest", MessagesMaxQueue: 2}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := c.Mail.Send(mail.Letter{From: "user:customer", To: "agent:worker", Body: "x", NeedsReply: true}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := h(t, "agent.status.show")(c, registry.Params{"name": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	got := res.(AgentStatus)
	if got.MessagesPending != 2 || got.MessagesMaxQueue != 2 || !got.MessagesQueueFull {
		t.Fatalf("message queue status = %#v", got)
	}
}

func TestIterationExtendTimeoutCommand(t *testing.T) {
	t.Parallel()
	c, as, fc := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "smoke", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	fc.extendResult = dispatch.IterationTimeoutExtension{TimeoutDeadline: "soft", HardTimeoutDeadline: "hard", TimeoutExtensions: 2, ShimSync: "pending"}
	res, err := h(t, "iteration.extend-timeout")(c, registry.Params{"name": "smoke", "id": "smoke-1"})
	if err != nil || fc.extendName != "smoke" || fc.extendID != "smoke-1" {
		t.Fatalf("res=%#v err=%v control=%+v", res, err, fc)
	}
	out := res.(IterationTimeoutResult)
	if out.ShimSync != "pending" || out.TimeoutExtensions != 2 {
		t.Fatalf("result = %#v", out)
	}
	fc.extendErr = agent.ErrNoIterationTimeout
	_, err = h(t, "iteration.extend-timeout")(c, registry.Params{"name": "smoke", "id": "smoke-1"})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Status != 422 {
		t.Fatalf("error = %#v", err)
	}
}

func TestAgentStopAndRm(t *testing.T) {
	t.Parallel()
	c, as, fc := ctxWithStore(t)
	as.Create(agent.Agent{Name: "smoke"})
	if _, err := h(t, "agent.stop")(c, registry.Params{"name": "smoke"}); err != nil {
		t.Fatal(err)
	}
	if fc.stopped != "smoke" {
		t.Fatalf("stop not routed: %q", fc.stopped)
	}
	if _, err := h(t, "agent.rm")(c, registry.Params{"name": "smoke", "force": true}); err != nil {
		t.Fatal(err)
	}
	if fc.removed != "smoke" {
		t.Fatalf("rm not routed: %q", fc.removed)
	}
	// Default rm removes the agent and keeps its history.
	if fc.removeMode != store.RemoveModeRemove {
		t.Fatalf("rm mode = %q, want remove", fc.removeMode)
	}
	// --purge routes through as a hard delete.
	if _, err := h(t, "agent.rm")(c, registry.Params{"name": "smoke", "force": true, "purge": true}); err != nil {
		t.Fatal(err)
	}
	if fc.removeMode != store.RemoveModePurge {
		t.Fatalf("rm --purge mode = %q, want purge", fc.removeMode)
	}
	// reprovision routes name + image through to Control.Reprovision.
	if _, err := h(t, "agent.reprovision")(c, registry.Params{"name": "smoke", "image": "img:v2"}); err != nil {
		t.Fatal(err)
	}
	if fc.reprovisioned != "smoke" || fc.reprovImage != "img:v2" {
		t.Fatalf("reprovision not routed: name=%q image=%q", fc.reprovisioned, fc.reprovImage)
	}
}

func TestAgentInspectNotFound(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	if _, err := h(t, "agent.inspect")(c, registry.Params{"name": "ghost"}); err == nil {
		t.Fatal("inspect of missing agent should error")
	}
}

func TestAgentInspectReportsEffectiveCwd(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)

	// Empty Cwd -> effective cwd is the agent's workdir, never blank.
	as.Create(agent.Agent{Name: "nocwd"})
	v, err := h(t, "agent.inspect")(c, registry.Params{"name": "nocwd"})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(c.BaseDir, "agents", "nocwd", "workdir")
	if got := v.(AgentView).Cwd; got != want {
		t.Fatalf("effective cwd: got %q want %q", got, want)
	}

	// Explicit Cwd is reported verbatim.
	as.Create(agent.Agent{Name: "setcwd", Cwd: "/srv/work"})
	v, err = h(t, "agent.inspect")(c, registry.Params{"name": "setcwd"})
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(AgentView).Cwd; got != "/srv/work" {
		t.Fatalf("explicit cwd: got %q want %q", got, "/srv/work")
	}
}

// The four calendar limits are an atomic agent configuration: malformed input
// must not partially replace the last accepted limits, and every agent view
// must expose the same derived budget projection.
func TestAgentBudgetSetIsAtomicAndProjected(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "alice", ImageRef: "basic:latest"}); err != nil {
		t.Fatal(err)
	}
	set := h(t, "agent.budget.set")
	params := registry.Params{"name": "alice", "hour_usd": "1.25", "day_usd": "2.50", "week_usd": "3.75", "month_usd": "5.00"}
	value, err := set(c, params)
	if err != nil {
		t.Fatal(err)
	}
	budget := value.(AgentBudget)
	if budget.HourUSD != 1.25 || budget.DayUSD != 2.50 || budget.WeekUSD != 3.75 || budget.MonthUSD != 5.00 {
		t.Fatalf("saved budget = %#v", budget)
	}

	bad := registry.Params{"name": "alice", "hour_usd": "9", "day_usd": "-1", "week_usd": "9", "month_usd": "9"}
	if _, err := set(c, bad); !isCode(err, "bad_budget") {
		t.Fatalf("invalid budget error = %v, want bad_budget", err)
	}
	inspect, err := h(t, "agent.inspect")(c, registry.Params{"name": "alice"})
	if err != nil {
		t.Fatal(err)
	}
	projected := inspect.(AgentView).Budget
	if projected.HourUSD != 1.25 || projected.DayUSD != 2.50 || projected.WeekUSD != 3.75 || projected.MonthUSD != 5.00 {
		t.Fatalf("budget changed after rejected update: %#v", projected)
	}
}

// Catches regressions where clone initialization sees the effective managed
// workdir instead of the raw configured CWD, or silently guesses message
// delivery defaults that belong to the persisted source agent.
func TestAgentInspectReportsCompleteCloneProjection(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{
		Name: "source", MessagesBatch: 17, MessagesMaxQueue: 1234,
	}); err != nil {
		t.Fatal(err)
	}

	value, err := h(t, "agent.inspect")(c, registry.Params{"name": "source"})
	if err != nil {
		t.Fatal(err)
	}
	got := value.(AgentView)
	if got.ConfiguredCwd != "" {
		t.Fatalf("configured_cwd = %#v, want raw empty configured value", got.ConfiguredCwd)
	}
	if got.Cwd == "" {
		t.Fatal("effective cwd is empty, want managed-workdir fallback")
	}
	if got.MessagesBatch != 17 || got.MessagesMaxQueue != 1234 {
		t.Fatalf("message limits = %#v/%#v, want 17/1234", got.MessagesBatch, got.MessagesMaxQueue)
	}
}

// The agents list is polled by the UI, so it computes each state from the row
// it already read and reads every budget in one query.
func TestAgentPsReadsStateAndBudgetWithoutPerAgentQueries(t *testing.T) {
	t.Parallel()
	c, as, fc := ctxWithStore(t)
	for _, name := range []string{"a1", "a2"} {
		if err := as.Create(agent.Agent{Name: name, ImageRef: "basic:latest", HarnessType: "stub", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := aiproxy.NewStore(c.Store, time.Now).SetAgentBudget("a2", aiproxy.AgentBudget{DayUSD: 3}); err != nil {
		t.Fatal(err)
	}
	fc.live = "running"
	res, err := h(t, "agent.ps")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if fc.liveByName != 0 || fc.liveOf != 0 || fc.liveLists != 1 {
		t.Fatalf("agent.ps called LiveState %d, LiveStatusOf %d and LiveStatuses %d times; want one LiveStatuses",
			fc.liveByName, fc.liveOf, fc.liveLists)
	}
	rows := res.(AgentListResult).Agents
	for _, row := range rows {
		if row.State != "running" {
			t.Fatalf("row %v state = %v", row.Name, row.State)
		}
		want := 0.0
		if row.Name == "a2" {
			want = 3
		}
		if got := row.Budget.DayUSD; got != want {
			t.Fatalf("row %v day_usd = %v, want %v", row.Name, got, want)
		}
	}
}

func TestAgentScheduleInspectAndListProjection(t *testing.T) {
	t.Parallel()
	c, agents, _ := ctxWithStore(t)
	if err := agents.Create(agent.Agent{Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	rule := "DTSTART:20261018T000000\nRRULE:FREQ=DAILY;BYHOUR=9;BYMINUTE=30;BYSECOND=0"
	fakeCalendar(t, c, map[string]string{"worker": rule})
	inspect, err := h(t, "agent.inspect")(c, registry.Params{"name": "worker"})
	if err != nil {
		t.Fatal(err)
	}
	ps, err := h(t, "agent.ps")(c, registry.Params{})
	view, row := inspect.(AgentView), mustAgentRows(t, ps, err)[0]
	for _, got := range [][2]string{{view.Schedule, view.ScheduleNextAt}, {row.Schedule, row.ScheduleNextAt}} {
		next, perr := time.Parse(time.RFC3339, got[1])
		if got[0] != rule || perr != nil || next.In(time.Local).Hour() != 9 {
			t.Fatalf("schedule projection = %#v", got)
		}
	}
}

func isCode(err error, code string) bool {
	var ue api.UserError
	if errors.As(err, &ue) {
		return ue.Code == code
	}
	var pe *registry.ParamError
	return errors.As(err, &pe) && pe.Code == code
}

// agent.ps tells a running agent's iteration start and every agent's latest
// iteration start, so the list needs no per-agent status call.
func TestAgentPsReportsIterationTimes(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	for _, name := range []string{"busy", "idle", "fresh"} {
		if err := as.Create(agent.Agent{Name: name, ImageRef: "basic:latest"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, it := range []agent.Iteration{
		{ID: "busy-1", Agent: "busy", Status: "done", StartedAt: "2026-07-14T09:00:00Z"},
		{ID: "busy-2", Agent: "busy", Status: "running", StartedAt: "2026-07-14T10:00:00Z"},
		{ID: "idle-1", Agent: "idle", Status: "done", StartedAt: "2026-07-14T08:00:00Z"},
		{ID: "idle-2", Agent: "idle", Status: "timeout", StartedAt: "2026-07-14T08:30:00Z"},
	} {
		if err := as.CreateIteration(it); err != nil {
			t.Fatal(err)
		}
	}
	ps, err := h(t, "agent.ps")(c, registry.Params{})
	rows := map[string]AgentRow{}
	for _, row := range mustAgentRows(t, ps, err) {
		rows[row.Name] = row
	}
	if got := rows["busy"]; got.CurrentIterationStartedAt != "2026-07-14T10:00:00Z" || got.LastIterationAt != "2026-07-14T10:00:00Z" {
		t.Fatalf("busy = %q / %q", got.CurrentIterationStartedAt, got.LastIterationAt)
	}
	if got := rows["idle"]; got.CurrentIterationStartedAt != "" || got.LastIterationAt != "2026-07-14T08:30:00Z" {
		t.Fatalf("idle = %q / %q", got.CurrentIterationStartedAt, got.LastIterationAt)
	}
	if got := rows["fresh"]; got.CurrentIterationStartedAt != "" || got.LastIterationAt != "" {
		t.Fatalf("fresh = %q / %q", got.CurrentIterationStartedAt, got.LastIterationAt)
	}
	raw, err := json.Marshal(rows["idle"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "current_iteration_started_at") || !strings.Contains(string(raw), `"last_iteration_at":"2026-07-14T08:30:00Z"`) {
		t.Fatalf("idle JSON = %s", raw)
	}
}

func TestAgentGroupProjections(t *testing.T) {
	t.Parallel()
	c, as, _ := ctxWithStore(t)
	if err := as.Create(agent.Agent{Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	a, err := as.Get("worker")
	if err != nil {
		t.Fatal(err)
	}
	var preview string
	c.PrepareIteration = func(_ context.Context, req protocol.IterationPrepareRequest) (protocol.IterationPrepareResponse, bool, error) {
		preview = req.AgentConfig.Group
		return protocol.IterationPrepareResponse{}, false, nil
	}
	check := func(want string) {
		t.Helper()
		ps, err := h(t, "agent.ps")(c, registry.Params{})
		if err != nil || ps.(AgentListResult).Agents[0].Group != want {
			t.Errorf("ps want %q: %v %v", want, ps, err)
		}
		inspect, err := h(t, "agent.inspect")(c, registry.Params{"name": "worker"})
		if err != nil || inspect.(AgentView).Group != want {
			t.Errorf("inspect want %q: %v %v", want, inspect, err)
		}
		if _, err := previewGoal(t.Context(), c, a); err != nil || preview != want {
			t.Errorf("preview = %q, want %q: %v", preview, want, err)
		}
	}
	c.GroupServices = groupstest.Start(t, as, t.TempDir())
	if _, err := c.GroupServices.Assign(t.Context(), "team", groupproto.Member{Name: a.Name, Incarnation: a.ModuleView().Incarnation}); err != nil {
		t.Fatal(err)
	}
	check("team")
	a.Model = "opus"
	if err := as.Update(a); err != nil {
		t.Fatal(err)
	}
	check("team")
	c.GroupServices = groupproto.Services{}
	check("")
	c.GroupServices = testutil.GroupSnapshot(groupproto.Group{Name: "team", Members: []groupproto.Member{{Name: a.Name, Incarnation: "other"}}})
	check("")
}
