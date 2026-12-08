package scripts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// fakeControl is a port of the fakeScriptControl of the daemon's command
// tests (internal/commands/scripts_test.go), on the module's types.
type fakeControl struct {
	definitions map[string]Definition
	runs        map[string][]Run
	// scheduled records the last ScheduleScript input; err, when set, is
	// returned by RemoveScript.
	scheduled CreateSchedule
	created   CreateOnce
	cancelled string
	removeErr error
}

func newFakeControl() *fakeControl {
	return &fakeControl{definitions: map[string]Definition{}, runs: map[string][]Run{}}
}

func (f *fakeControl) RunOnce(owner string, in CreateOnce) (Definition, Run, error) {
	f.created = in
	definition := Definition{ID: "scr-1", Agent: owner, Name: in.Name, Description: in.Description, Command: in.Command, Mode: ModeOnce, State: StateActive}
	run := Run{ID: "srun-1", ScriptID: definition.ID, Agent: owner, Status: RunPending}
	definition.LatestRun = &run
	f.definitions[definition.ID], f.runs[definition.ID] = definition, []Run{run}
	return definition, run, nil
}

func (f *fakeControl) ScheduleScript(owner string, in CreateSchedule) (Definition, Run, error) {
	f.scheduled = in
	if in.IntervalSeconds <= 0 {
		return Definition{}, Run{}, errors.New("recurring interval must be positive")
	}
	definition := Definition{ID: "scr-2", Agent: owner, Name: in.Name, Description: in.Description, Command: in.Command, Mode: ModeEvery, IntervalSeconds: in.IntervalSeconds, State: StateActive}
	run := Run{ID: "srun-2", ScriptID: definition.ID, Agent: owner, Status: RunPending}
	f.definitions[definition.ID], f.runs[definition.ID] = definition, []Run{run}
	return definition, run, nil
}

func (f *fakeControl) RerunScript(owner, id string) (Run, error) {
	if _, ok := f.definitions[id]; !ok {
		return Run{}, ErrNotFound
	}
	run := Run{ID: "srun-rerun", ScriptID: id, Agent: owner, Status: RunPending}
	f.runs[id] = append([]Run{run}, f.runs[id]...)
	return run, nil
}

func (f *fakeControl) ListScripts(owner string) ([]Definition, error) {
	out := make([]Definition, 0, len(f.definitions))
	for _, definition := range f.definitions {
		if definition.Agent == owner {
			out = append(out, definition)
		}
	}
	return out, nil
}

func (f *fakeControl) ListScriptRuns(_, id string) ([]Run, error) {
	if _, ok := f.definitions[id]; !ok {
		return nil, ErrNotFound
	}
	return f.runs[id], nil
}

func (f *fakeControl) GetScriptRun(owner, id string) (Run, error) {
	for _, runs := range f.runs {
		for _, run := range runs {
			if run.Agent == owner && run.ID == id {
				return run, nil
			}
		}
	}
	return Run{}, ErrNotFound
}

func (f *fakeControl) LogScriptRun(owner, id string) (string, error) {
	if _, err := f.GetScriptRun(owner, id); err != nil {
		return "", err
	}
	return "log", nil
}

func (f *fakeControl) OpenScriptLog(owner, id string) (io.ReadCloser, string, error) {
	if _, err := f.GetScriptRun(owner, id); err != nil {
		return nil, "", err
	}
	return io.NopCloser(bytes.NewReader([]byte("log"))), "run.log", nil
}

func (f *fakeControl) CancelScriptTarget(_, id string) error {
	f.cancelled = id
	return nil
}

func (f *fakeControl) RemoveScript(owner, id string) error {
	if f.removeErr != nil {
		return f.removeErr
	}
	definition, ok := f.definitions[id]
	if !ok || definition.Agent != owner {
		return ErrNotFound
	}
	if definition.State == StateActive {
		return ErrActive
	}
	delete(f.definitions, id)
	return nil
}

// addFinishedRun is the helper of the daemon's golden test: a finished run
// with a pid and an exit code becomes the latest run of the script id.
func addFinishedRun(fake *fakeControl, id string) {
	pid, code := 4242, 3
	run := Run{ID: "srun-done", ScriptID: id, Agent: "alice", Status: RunFailed, PID: &pid, ExitCode: &code,
		CreatedAt: "2026-07-14T10:00:00Z", StartedAt: "2026-07-14T10:00:01Z", FinishedAt: "2026-07-14T10:00:02Z", LogPath: "/logs/srun-done.log"}
	fake.runs[id] = append([]Run{run}, fake.runs[id]...)
	definition := fake.definitions[id]
	definition.LatestRun = &run
	fake.definitions[id] = definition
}

// servedModule is a module whose handlers use the fake control and core,
// without a store or supervisor.
func servedModule(t *testing.T, core modkit.Core, ctl control) http.Handler {
	t.Helper()
	m := New(Config{Version: "0.116.0"})
	m.serve(&state{core: core, ctl: ctl})
	return m.Handler()
}

// callCommand sends one command call as the gateway does and returns the
// status and the decoded envelope.
func callCommand(t *testing.T, h http.Handler, path string, params map[string]any) (int, envelope) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"params": params})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/commands/"+path, bytes.NewReader(body))
	r.Header.Set(modproto.HeaderCaller, "operator")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var env envelope
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("%s body %q: %v", path, w.Body.String(), err)
	}
	return w.Code, env
}

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// TestCommandsMatchTheDaemonGolden replays the script calls of the daemon's
// TestWorkflowsResponsesMatchGolden against the module and compares each
// answer with the recorded response in
// internal/commands/testdata/workflows_responses.golden.json.
func TestCommandsMatchTheDaemonGolden(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../commands/testdata/workflows_responses.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]json.RawMessage
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	core := newFakeCore()
	core.addAgent("alice", t.TempDir(), t.TempDir())
	fake := newFakeControl()
	h := servedModule(t, core, fake)
	call := func(label, path string, params map[string]any) {
		t.Helper()
		status, env := callCommand(t, h, path, params)
		if status != 200 || !env.OK {
			t.Fatalf("%s: %d %+v", label, status, env.Error)
		}
		want, ok := golden[label]
		if !ok {
			t.Fatalf("golden has no %q", label)
		}
		if canonical(t, env.Result) != canonical(t, want) {
			t.Errorf("%s:\n module: %s\n golden: %s", label, canonical(t, env.Result), canonical(t, want))
		}
	}
	call("script.ls empty", "script.ls", map[string]any{"name": "alice"})
	call("script.run", "script.run", map[string]any{"name": "alice", "script_name": "check", "description": "check repo", "command": "make check"})
	addFinishedRun(fake, "scr-1")
	call("script.ls latest run", "script.ls", map[string]any{"name": "alice"})
	call("script.runs", "script.runs", map[string]any{"name": "alice", "id": "scr-1"})
	call("script.run-get finished", "script.run-get", map[string]any{"name": "alice", "id": "srun-done"})
	call("script.run-get pending", "script.run-get", map[string]any{"name": "alice", "id": "srun-1"})
	call("script.logs", "script.logs", map[string]any{"name": "alice", "id": "srun-done"})
	call("script.rerun", "script.rerun", map[string]any{"name": "alice", "id": "scr-1"})
	call("script.cancel", "script.cancel", map[string]any{"name": "alice", "id": "scr-1"})
	definition := fake.definitions["scr-1"]
	definition.State = StateCancelled
	fake.definitions["scr-1"] = definition
	call("script.rm", "script.rm", map[string]any{"name": "alice", "id": "scr-1"})
	// registry.Bind hands the module integers as JSON numbers.
	call("script.schedule", "script.schedule", map[string]any{"name": "alice", "script_name": "poll", "description": "poll repo", "command": "make poll", "interval_seconds": 60, "quiet_exit": 111})
	if fake.scheduled.QuietExit == nil || *fake.scheduled.QuietExit != 111 {
		t.Fatalf("quiet_exit not passed on: %+v", fake.scheduled)
	}
}

func canonical(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return jsonText(t, v)
}

// TestScriptCommandsExposeDefinitionsAndRuns is the port of the daemon test
// of the same name.
func TestScriptCommandsExposeDefinitionsAndRuns(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.addAgent("alice", t.TempDir(), t.TempDir())
	h := servedModule(t, core, newFakeControl())
	status, env := callCommand(t, h, "script.run", map[string]any{"name": "alice", "script_name": "check", "description": "check repo", "command": "make check"})
	var created AgentScriptStarted
	if status != 200 || json.Unmarshal(env.Result, &created) != nil {
		t.Fatalf("run = %d %+v", status, env)
	}
	if created.Script.Mode != ModeOnce || created.Run.Status != RunPending {
		t.Fatalf("created=%#v", created)
	}
	status, env = callCommand(t, h, "script.runs", map[string]any{"name": "alice", "id": "scr-1"})
	var runs AgentScriptRunList
	if status != 200 || json.Unmarshal(env.Result, &runs) != nil || runs.Count != 1 {
		t.Fatalf("runs = %d %s", status, env.Result)
	}
}

// TestScheduleWithoutQuietExitPassesNil keeps the deprecated argument absent
// when the caller does not send it.
func TestScheduleWithoutQuietExitPassesNil(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.addAgent("alice", t.TempDir(), t.TempDir())
	fake := newFakeControl()
	h := servedModule(t, core, fake)
	status, env := callCommand(t, h, "script.schedule", map[string]any{"name": "alice", "script_name": "poll", "description": "d", "command": "c", "interval_seconds": 5})
	if status != 200 || fake.scheduled.QuietExit != nil || fake.scheduled.IntervalSeconds != 5 {
		t.Fatalf("schedule = %d %+v %+v", status, env, fake.scheduled)
	}
}

// TestCommandsAnswerAnUnknownAgentAsGetAgent checks every command against an
// agent the core does not know: 400 not_found "agent <name> not found", the
// answer of the daemon's getAgent, and the control is never called.
func TestCommandsAnswerAnUnknownAgentAsGetAgent(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	fake := newFakeControl()
	h := servedModule(t, core, fake)
	for _, p := range scriptCommandPaths {
		params := map[string]any{"name": "ghost", "id": "scr-1", "script_name": "n", "description": "d", "command": "c", "interval_seconds": 5}
		status, env := callCommand(t, h, p, params)
		if status != 400 || env.Error.Code != "not_found" || env.Error.Message != "agent ghost not found" {
			t.Errorf("%s = %d %+v", p, status, env.Error)
		}
	}
	if len(fake.definitions) != 0 || fake.cancelled != "" {
		t.Fatalf("control called for an unknown agent: %+v", fake)
	}
}

// TestCommandsAnswerUnavailableWhenTheCoreIsUnreachable uses a client of a
// socket nobody listens on.
func TestCommandsAnswerUnavailableWhenTheCoreIsUnreachable(t *testing.T) {
	t.Parallel()
	client := modkit.NewClient(t.TempDir()+"/missing.sock", "token")
	h := servedModule(t, client, newFakeControl())
	status, env := callCommand(t, h, "script.ls", map[string]any{"name": "alice"})
	if status != 503 || env.Error.Code != "unavailable" || !strings.Contains(env.Error.Message, "core") {
		t.Fatalf("ls = %d %+v", status, env.Error)
	}
}

// TestCommandErrorsMapAsTheDaemon ports the script cases of the daemon's
// error mapping (internal/api/errors.go, TestDomainErrorStatusParity).
func TestCommandErrorsMapAsTheDaemon(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		err    error
		status int
		code   string
		msg    string
	}{
		{"not found", ErrNotFound, 404, "not_found", "script or run not found"},
		{"wrapped not found", errorsJoin("script scr-1", ErrNotFound), 404, "not_found", "script or run not found"},
		{"active", errorsJoin("cannot remove active script", ErrActive), 409, "script_active", ErrActive.Error()},
		{"mode", ErrMode, 409, "script_mode", ErrMode.Error()},
		{"conflict", ErrConflict, 409, "script_conflict", ErrConflict.Error()},
		{"invalid", errorsJoin("invalid script: name is required", ErrInvalid), 400, "invalid_script", "invalid script: name is required: invalid script"},
		{"plain", errors.New("secret internal detail"), 500, "internal", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			core := newFakeCore()
			core.addAgent("alice", t.TempDir(), t.TempDir())
			fake := newFakeControl()
			fake.removeErr = tc.err
			h := servedModule(t, core, fake)
			status, env := callCommand(t, h, "script.rm", map[string]any{"name": "alice", "id": "x"})
			if status != tc.status || env.Error.Code != tc.code || (tc.msg != "" && env.Error.Message != tc.msg) {
				t.Fatalf("rm = %d %+v; want %d %s %q", status, env.Error, tc.status, tc.code, tc.msg)
			}
			if strings.Contains(env.Error.Message, "secret internal detail") {
				t.Fatalf("leaks the internal error: %+v", env.Error)
			}
		})
	}
}

func errorsJoin(text string, sentinel error) error {
	return &wrapped{text: text, err: sentinel}
}

type wrapped struct {
	text string
	err  error
}

func (w *wrapped) Error() string { return w.text + ": " + w.err.Error() }
func (w *wrapped) Unwrap() error { return w.err }

// TestCommandsBeforeStartAreUnavailable: until Start has opened the store the
// commands answer 503 instead of touching nothing.
func TestCommandsBeforeStartAreUnavailable(t *testing.T) {
	t.Parallel()
	h := New(Config{Version: "0.116.0"}).Handler()
	status, env := callCommand(t, h, "script.ls", map[string]any{"name": "alice"})
	if status != 503 || env.Error.Code != "unavailable" {
		t.Fatalf("ls = %d %+v", status, env.Error)
	}
	if !reflect.DeepEqual(env.Result, json.RawMessage(nil)) {
		t.Fatalf("result = %s", env.Result)
	}
}
