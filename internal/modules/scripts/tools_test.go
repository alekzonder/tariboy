package scripts

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// agentCall sends an agent route request with the identity the gateway sets.
func agentCall(t *testing.T, h http.Handler, agent, method, path, body string) (int, map[string]any, envelope) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if agent != "" {
		r.Header.Set(modproto.HeaderCaller, "agent")
		r.Header.Set(modproto.HeaderAgent, agent)
		r.Header.Set(modproto.HeaderIteration, "it-1")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s %s body %q: %v", method, path, w.Body.String(), err)
	}
	var result map[string]any
	if env.OK && len(env.Result) > 0 && env.Result[0] == '{' {
		if err := json.Unmarshal(env.Result, &result); err != nil {
			t.Fatal(err)
		}
	}
	return w.Code, result, env
}

func agentModule(t *testing.T) (http.Handler, *fakeControl) {
	t.Helper()
	core := newFakeCore()
	core.addAgent("smoke", t.TempDir(), t.TempDir())
	fake := newFakeControl()
	return servedModule(t, core, fake), fake
}

// TestScriptToolsCreateAndCancel is the port of the agentapi test of the
// same name.
func TestScriptToolsCreateAndCancel(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	status, res, _ := agentCall(t, h, "smoke", "POST", "/tools/script/run", `{"name":"ci","description":"check","command":"true"}`)
	if status != http.StatusOK || res["script"].(map[string]any)["id"] != "scr-1" || fake.created.Command != "true" {
		t.Fatalf("add status=%d result=%v create=%#v", status, res, fake.created)
	}
	status, _, env := agentCall(t, h, "smoke", "POST", "/tools/script/cancel", `{"id":"scr-1"}`)
	if !env.OK || status != http.StatusOK || fake.cancelled != "scr-1" {
		t.Fatalf("cancel status=%d id=%q", status, fake.cancelled)
	}
	var cancelled map[string]any
	_ = json.Unmarshal(env.Result, &cancelled)
	if cancelled["id"] != "scr-1" || cancelled["cancelled"] != true {
		t.Fatalf("cancel result = %v", cancelled)
	}
}

// TestScriptToolRunInvokesTheControl is the script half of the agentapi
// TestScheduleAddAndScriptRun.
func TestScriptToolRunInvokesTheControl(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	body, _ := json.Marshal(map[string]any{"name": "greet", "description": "greet", "command": "echo hi"})
	if _, _, env := agentCall(t, h, "smoke", "POST", "/tools/script/run", string(body)); !env.OK || fake.created.Name != "greet" {
		t.Fatalf("script run not invoked: ran=%q", fake.created.Name)
	}
}

// TestScriptToolsRejectActiveRemoval is the port of the agentapi test of the
// same name.
func TestScriptToolsRejectActiveRemoval(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	fake.removeErr = ErrActive
	status, _, env := agentCall(t, h, "smoke", "POST", "/tools/script/rm", `{"id":"scr-1"}`)
	if env.OK || status != http.StatusConflict || env.Error.Code != "script_active" {
		t.Fatalf("remove status=%d env=%+v", status, env)
	}
}

// TestScriptToolErrorStatusParity ports the script cases and the plain error
// of the agentapi TestDomainErrorStatusParity on /tools/script/rm.
func TestScriptToolErrorStatusParity(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"script not found", ErrNotFound, 404, "not_found"},
		{"script active", ErrActive, 409, "script_active"},
		{"script mode", ErrMode, 409, "script_mode"},
		{"script conflict", ErrConflict, 409, "script_conflict"},
		{"plain error", errors.New("secret internal detail"), 500, "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, fake := agentModule(t)
			fake.removeErr = tc.err
			status, _, env := agentCall(t, h, "smoke", "POST", "/tools/script/rm", `{"id":"x"}`)
			if status != tc.status || env.Error.Code != tc.code {
				t.Fatalf("= %d %q; want %d %q", status, env.Error.Code, tc.status, tc.code)
			}
			if strings.Contains(env.Error.Message, "secret internal detail") {
				t.Fatalf("leaks the internal error: %+v", env.Error)
			}
		})
	}
}

// TestAgentBadJSONHidesDecoderText is the port of the agentapi test of the
// same name.
func TestAgentBadJSONHidesDecoderText(t *testing.T) {
	t.Parallel()
	h, _ := agentModule(t)
	status, _, env := agentCall(t, h, "smoke", "POST", "/tools/script/rm", `{"id":`)
	if env.OK || status != http.StatusBadRequest || env.Error.Code != "bad_json" || env.Error.Message != "request body is not valid JSON" {
		t.Fatalf("bad json = %d %+v", status, env.Error)
	}
}

func TestAgentRouteWithoutIdentityIsBadRequest(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	for _, route := range [][2]string{{"POST", "/tools/script/run"}, {"GET", "/tools/script/ls"}, {"GET", "/tools/script/runs/scr-1"},
		{"GET", "/tools/script/logs/srun-1"}, {"POST", "/tools/script/schedule"}, {"POST", "/tools/script/rerun"},
		{"POST", "/tools/script/cancel"}, {"POST", "/tools/script/rm"}} {
		status, _, env := agentCall(t, h, "", route[0], route[1], `{"id":"scr-1","name":"n","description":"d","command":"c","interval_seconds":5,"agent":"smoke"}`)
		if status != http.StatusBadRequest || env.Error.Code != "bad_request" {
			t.Errorf("%s %s = %d %+v", route[0], route[1], status, env.Error)
		}
	}
	if fake.created.Name != "" || fake.cancelled != "" {
		t.Fatalf("control called without identity: %+v", fake)
	}
}

// TestAgentRoutesUseOnlyTheHeaderIdentity: an agent name in the body or the
// query never selects the agent.
func TestAgentRoutesUseOnlyTheHeaderIdentity(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	status, res, _ := agentCall(t, h, "smoke", "POST", "/tools/script/run?agent=other&name=other", `{"agent":"other","name":"ci","description":"d","command":"true"}`)
	if status != 200 || res["script"].(map[string]any)["agent"] != "smoke" {
		t.Fatalf("run = %d %v", status, res)
	}
	if _, ok := fake.definitions["scr-1"]; !ok || fake.definitions["scr-1"].Agent != "smoke" {
		t.Fatalf("definition = %+v", fake.definitions)
	}
}

// TestScriptToolViews pins the agent views: no cancel_requested, pid and
// exit_code only when set, latest_run nested, lists with count, and the
// description defaulting to the name.
func TestScriptToolViews(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	status, res, _ := agentCall(t, h, "smoke", "POST", "/tools/script/run", `{"name":"ci","command":"true"}`)
	if status != 200 || fake.created.Description != "ci" {
		t.Fatalf("description default: %d %+v", status, fake.created)
	}
	wantRun := map[string]any{"id": "srun-1", "script_id": "scr-1", "agent": "smoke", "status": "pending",
		"created_at": "", "started_at": "", "finished_at": "", "log_path": ""}
	wantScript := map[string]any{"id": "scr-1", "agent": "smoke", "name": "ci", "description": "ci", "command": "true",
		"mode": "once", "interval_seconds": float64(0), "state": "active", "created_at": "", "next_run_at": "", "latest_run": wantRun}
	if jsonText(t, res) != jsonText(t, map[string]any{"script": wantScript, "run": wantRun}) {
		t.Fatalf("run view = %s", jsonText(t, res))
	}
	pid, code := 7, 0
	done := Run{ID: "srun-0", ScriptID: "scr-1", Agent: "smoke", Status: RunSucceeded, PID: &pid, ExitCode: &code, LogPath: "/l"}
	fake.runs["scr-1"] = append(fake.runs["scr-1"], done)
	_, res, _ = agentCall(t, h, "smoke", "GET", "/tools/script/runs/scr-1", "")
	runs := res["runs"].([]any)
	if res["count"] != float64(2) || len(runs) != 2 {
		t.Fatalf("runs = %v", res)
	}
	last := runs[1].(map[string]any)
	if last["pid"] != float64(7) || last["exit_code"] != float64(0) || last["cancel_requested"] != nil {
		t.Fatalf("finished run view = %v", last)
	}
	_, res, _ = agentCall(t, h, "smoke", "GET", "/tools/script/logs/srun-0", "")
	if res["log"] != "log" || res["run"].(map[string]any)["id"] != "srun-0" {
		t.Fatalf("logs = %v", res)
	}
	_, res, _ = agentCall(t, h, "smoke", "GET", "/tools/script/ls", "")
	if res["count"] != float64(1) || len(res["scripts"].([]any)) != 1 {
		t.Fatalf("ls = %v", res)
	}
	_, _, env := agentCall(t, h, "smoke", "POST", "/tools/script/rerun", `{"id":"scr-1"}`)
	var rerun map[string]any
	_ = json.Unmarshal(env.Result, &rerun)
	if rerun["id"] != "srun-rerun" {
		t.Fatalf("rerun = %s", env.Result)
	}
	_, _, env = agentCall(t, h, "smoke", "GET", "/tools/script/runs/missing", "")
	if env.OK || env.Error.Code != "not_found" {
		t.Fatalf("runs of a missing script = %+v", env)
	}
}

// TestScriptToolScheduleKeepsTheDeprecatedQuietExit passes quiet_exit on to
// the schedule as the daemon did, and defaults the description.
func TestScriptToolScheduleKeepsTheDeprecatedQuietExit(t *testing.T) {
	t.Parallel()
	h, fake := agentModule(t)
	status, res, _ := agentCall(t, h, "smoke", "POST", "/tools/script/schedule", `{"name":"poll","command":"true","interval_seconds":30,"quiet_exit":3}`)
	if status != 200 || fake.scheduled.QuietExit == nil || *fake.scheduled.QuietExit != 3 || fake.scheduled.Description != "poll" {
		t.Fatalf("schedule = %d %+v", status, fake.scheduled)
	}
	if res["script"].(map[string]any)["interval_seconds"] != float64(30) {
		t.Fatalf("schedule view = %v", res)
	}
	_, _, _ = agentCall(t, h, "smoke", "POST", "/tools/script/schedule", `{"name":"poll","command":"true","interval_seconds":30}`)
	if fake.scheduled.QuietExit != nil {
		t.Fatalf("absent quiet_exit = %v", *fake.scheduled.QuietExit)
	}
}

// TestScriptToolScheduleOnTheStoreWrapsTheLegacyQuietExit runs the deprecated
// quiet_exit through the real store: a value other than 111 wraps the command.
func TestScriptToolScheduleOnTheStoreWrapsTheLegacyQuietExit(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	sup := hs.supervisor()
	m := New(Config{Version: "0.116.0"})
	m.serve(&state{core: hs.core, ctl: sup, st: hs.st, sup: sup})
	h := m.Handler()
	status, res, env := agentCall(t, h, "worker", "POST", "/tools/script/schedule", `{"name":"poll","description":"d","command":"true","interval_seconds":30,"quiet_exit":3}`)
	if status != 200 {
		t.Fatalf("schedule = %d %+v", status, env.Error)
	}
	command := res["script"].(map[string]any)["command"].(string)
	if command == "true" || !strings.Contains(command, "true") {
		t.Fatalf("command not wrapped: %q", command)
	}
	status, _, env = agentCall(t, h, "worker", "POST", "/tools/script/schedule", `{"name":"poll","description":"d","command":"true","interval_seconds":30,"quiet_exit":300}`)
	if status != 400 || env.Error.Code != "invalid_script" {
		t.Fatalf("bad quiet_exit = %d %+v", status, env.Error)
	}
}
