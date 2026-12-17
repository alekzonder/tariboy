package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeModuleHost is the module host as moduleData sees it.
type fakeModuleHost struct {
	modules []modulehost.ModuleInfo
	off     bool
	answers map[string]json.RawMessage // module -> agent.export data or nightly result
	errs    map[string]error           // module -> hook error
	calls   []string                   // "<module> <hook> <timeout>"
	bodies  map[string]any
}

func (f *fakeModuleHost) Modules() []modulehost.ModuleInfo                   { return f.modules }
func (f *fakeModuleHost) ModulesWithError() ([]modulehost.ModuleInfo, error) { return f.modules, nil }
func (f *fakeModuleHost) ModulesOff() bool                                   { return f.off }

func (f *fakeModuleHost) Hook(module, name string, in, out any, timeout time.Duration) error {
	f.calls = append(f.calls, module+" "+name+" "+timeout.String())
	if f.bodies == nil {
		f.bodies = map[string]any{}
	}
	f.bodies[module+" "+name] = in
	if err := f.errs[module]; err != nil {
		return err
	}
	if resp, ok := out.(*modproto.ExportResponse); ok {
		resp.Data = f.answers[module]
	}
	if name == modproto.HookMaintenanceNightly && f.answers[module] != nil {
		return json.Unmarshal(f.answers[module], out)
	}
	return nil
}

func moduleInfo(name string, enabled, running bool, hooks ...string) modulehost.ModuleInfo {
	return modulehost.ModuleInfo{Name: name, Enabled: enabled, Running: running,
		Manifest: modulehost.Manifest{Name: name, ProtocolVersion: modproto.ProtocolV2, Hooks: hooks}}
}

func TestModuleDataExport(t *testing.T) {
	t.Parallel()
	host := &fakeModuleHost{
		modules: []modulehost.ModuleInfo{
			moduleInfo("scripts", true, true, modproto.HookAgentExport),
			moduleInfo("empty", true, true, modproto.HookAgentExport),
			moduleInfo("nohook", true, true, modproto.HookModuleStop),
			moduleInfo("stopped-nohook", false, false),
		},
		answers: map[string]json.RawMessage{"scripts": json.RawMessage(`{"tables":{}}`)},
	}
	got, err := newModuleData(host).Export("bot")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || string(got["scripts"]) != `{"tables":{}}` {
		t.Fatalf("export = %v", got)
	}
	timeout := modproto.AgentDataHookTimeout.String()
	if !slices.Equal(host.calls, []string{"empty agent.export " + timeout, "scripts agent.export " + timeout}) {
		t.Fatalf("calls = %v", host.calls)
	}
	if req, _ := host.bodies["scripts agent.export"].(modproto.ExportRequest); req.Agent != "bot" {
		t.Fatalf("export body = %#v", host.bodies["scripts agent.export"])
	}
}

// TestModuleDataExportRefusesUnavailableModules: a module that declares
// agent.export but is disabled, not running or held off by --modules=off
// fails the backup with module_unavailable naming it; a hook error names it.
func TestModuleDataExportRefusesUnavailableModules(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		info modulehost.ModuleInfo
		off  bool
		err  error
		want string
	}{
		"disabled":    {info: moduleInfo("scripts", false, false, modproto.HookAgentExport), want: "disabled"},
		"groups":      {info: moduleInfo("groups", false, false, modproto.HookAgentExport), want: "disabled"},
		"not running": {info: moduleInfo("scripts", true, false, modproto.HookAgentExport), want: "not running"},
		"modules off": {info: moduleInfo("scripts", true, false, modproto.HookAgentExport), off: true, want: "--modules=off"},
		"stopped meanwhile": {info: moduleInfo("scripts", true, true, modproto.HookAgentExport),
			err: modulehost.ErrNotRunning, want: "not running"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host := &fakeModuleHost{modules: []modulehost.ModuleInfo{tc.info}, off: tc.off, errs: map[string]error{tc.info.Name: tc.err}}
			_, err := newModuleData(host).Export("bot")
			var ue api.UserError
			if !errors.As(err, &ue) || ue.Code != "module_unavailable" || ue.Status != 409 {
				t.Fatalf("export = %#v", err)
			}
			if strings.Contains(ue.Msg, " rm ") || strings.Contains(ue.Msg, "remove") {
				t.Errorf("backup suggests removing a module: %q", ue.Msg)
			}
			for _, want := range []string{"module " + tc.info.Name, tc.want, "module enable " + tc.info.Name, "back up again"} {
				if !strings.Contains(ue.Msg, want) {
					t.Errorf("message %q does not contain %q", ue.Msg, want)
				}
			}
		})
	}
	host := &fakeModuleHost{modules: []modulehost.ModuleInfo{moduleInfo("scripts", true, true, modproto.HookAgentExport)},
		errs: map[string]error{"scripts": errors.New("boom")}}
	_, err := newModuleData(host).Export("bot")
	var ue api.UserError
	if err == nil || errors.As(err, &ue) || !strings.Contains(err.Error(), "module scripts") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("hook error = %v", err)
	}
}

func TestModuleDataImportAndAvailable(t *testing.T) {
	t.Parallel()
	host := &fakeModuleHost{modules: []modulehost.ModuleInfo{
		moduleInfo("scripts", true, true, modproto.HookAgentImport),
		moduleInfo("disabled", false, false, modproto.HookAgentImport),
		moduleInfo("stopped", true, false, modproto.HookAgentImport),
		moduleInfo("nohook", true, true),
	}}
	md := newModuleData(host)
	for name, want := range map[string]bool{"scripts": true, "disabled": false, "stopped": false, "nohook": false, "missing": false} {
		if got := md.Available(name); got != want {
			t.Errorf("Available(%s) = %v, want %v", name, got, want)
		}
	}
	req := modproto.ImportRequest{Agent: "clone", OldName: "bot", AgentDir: "/abs/agents/clone", Data: json.RawMessage(`{}`)}
	if err := md.Import("scripts", req); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(host.calls, []string{"scripts agent.import " + modproto.AgentDataHookTimeout.String()}) {
		t.Fatalf("calls = %v", host.calls)
	}
	if got, _ := host.bodies["scripts agent.import"].(modproto.ImportRequest); got.Agent != "clone" || got.AgentDir != req.AgentDir {
		t.Fatalf("import body = %#v", host.bodies["scripts agent.import"])
	}
	host.errs = map[string]error{"scripts": errors.New("conflict")}
	if err := md.Import("scripts", req); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("import error = %v", err)
	}
}

// TestModuleDataAgentDataAndSnapshots: the removal report gets the
// agent_data of installed and enabled modules; the nightly backup snapshots
// the enabled modules that declare data.snapshot.
func TestModuleDataAgentDataAndSnapshots(t *testing.T) {
	t.Parallel()
	withData := func(info modulehost.ModuleInfo, names ...string) modulehost.ModuleInfo {
		for _, n := range names {
			info.Manifest.AgentData = append(info.Manifest.AgentData, modproto.AgentData{Name: n, OnRemove: "delete"})
		}
		return info
	}
	host := &fakeModuleHost{modules: []modulehost.ModuleInfo{
		withData(moduleInfo("scripts", true, false, modproto.HookDataSnapshot), "scripts", "script runs"),
		withData(moduleInfo("disabled", false, false, modproto.HookDataSnapshot), "notes"),
		moduleInfo("plain", true, true),
	}}
	md := newModuleData(host)
	want := []store.ModuleData{{Module: "scripts", Names: []string{"scripts", "script runs"}}}
	if got := md.AgentData(); len(got) != 1 || got[0].Module != want[0].Module || !slices.Equal(got[0].Names, want[0].Names) {
		t.Fatalf("agent data = %v", got)
	}
	if got := md.SnapshotModules(); !slices.Equal(got, []string{"scripts"}) {
		t.Fatalf("snapshot modules = %v", got)
	}
	if err := md.Snapshot("scripts", "/abs/backups/db/modules/scripts-x"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(host.calls, []string{"scripts data.snapshot " + modproto.SnapshotHookTimeout.String()}) {
		t.Fatalf("calls = %v", host.calls)
	}
	if got, _ := host.bodies["scripts data.snapshot"].(modproto.SnapshotRequest); got.Dir != "/abs/backups/db/modules/scripts-x" {
		t.Fatalf("snapshot body = %#v", host.bodies["scripts data.snapshot"])
	}
}

func TestModuleDataNightly(t *testing.T) {
	t.Parallel()
	const hook = modproto.HookMaintenanceNightly
	tasks := moduleInfo("tasks", true, true, hook)
	tasks.Bundled, tasks.Manifest.Exec = true, "tariboy-module-tasks"
	host := &fakeModuleHost{
		modules: []modulehost.ModuleInfo{
			moduleInfo("z", true, true, hook),
			tasks,
			moduleInfo("race", true, true, hook),
			moduleInfo("down", true, false, hook),
			moduleInfo("disabled", false, true, hook),
			moduleInfo("plain", true, true),
			moduleInfo("a", true, true, hook),
			moduleInfo("partial", true, true, hook),
		},
		errs: map[string]error{"a": context.DeadlineExceeded, "race": modulehost.ErrNotRunning},
		answers: map[string]json.RawMessage{
			"partial": json.RawMessage(`{"deleted":{"jobs":3},"error":"failed to purge logs"}`),
			"tasks":   json.RawMessage(`{"deleted":{"tasks":0,"task_idempotency":0,"mail":4}}`),
			"z":       json.RawMessage(`{"deleted":{"tasks":7,"mail":5,"module:partial:jobs":8}}`),
		},
	}
	cutoff := time.Date(2026, 10, 12, 3, 0, 0, 123456789, time.UTC)
	got, err := newModuleData(host).Nightly(31, cutoff)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, modulehost.ErrNotRunning) {
		t.Fatalf("nightly errors = %v", err)
	}
	for _, want := range []string{"module a", "module down", "module race", "module partial", "failed to purge logs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	want := map[string]int64{
		"tasks": 0, "task_idempotency": 0, "module:tasks:mail": 4,
		"module:partial:jobs": 3, "module:z:tasks": 7, "module:z:mail": 5, "module:z:module:partial:jobs": 8,
	}
	if !maps.Equal(got, want) {
		t.Errorf("counts = %v, want %v", got, want)
	}
	var calls []string
	for _, name := range []string{"a", "partial", "race", "tasks", "z"} {
		key := name + " " + hook
		calls = append(calls, key+" "+modproto.MaintenanceNightlyTimeout.String())
		if body := host.bodies[key]; body != (modproto.MaintenanceNightlyRequest{RetentionDays: 31, Cutoff: cutoff}) {
			t.Errorf("%s body = %#v", key, body)
		}
	}
	if !slices.Equal(host.calls, calls) {
		t.Errorf("calls = %v, want %v", host.calls, calls)
	}
}

func TestModuleDataNightlyModulesOff(t *testing.T) {
	t.Parallel()
	const hook = modproto.HookMaintenanceNightly
	tasks := moduleInfo("tasks", true, true, hook)
	tasks.Bundled, tasks.Manifest.Exec = true, "tariboy-module-tasks"
	process := moduleInfo("process", true, false, hook)
	process.Bundled, process.Manifest.Exec = true, "module-process"
	host := &fakeModuleHost{
		modules: []modulehost.ModuleInfo{tasks},
		answers: map[string]json.RawMessage{"tasks": json.RawMessage(`{"deleted":{"tasks":2},"error":"task_idempotency: failed"}`)},
	}
	got, err := newModuleData(host).Nightly(31, time.Now())
	if err == nil || err.Error() != "task_idempotency: failed" || !maps.Equal(got, map[string]int64{"tasks": 2}) || len(host.calls) != 1 {
		t.Fatalf("nightly with modules enabled = %v, %v, calls = %v", got, err, host.calls)
	}

	tasks.Running = false
	host.modules = []modulehost.ModuleInfo{tasks, process, moduleInfo("external", true, false, hook)}
	host.off = true
	host.calls = nil
	got, err = newModuleData(host).Nightly(31, time.Now())
	if err != nil || len(got) != 0 || len(host.calls) != 0 {
		t.Fatalf("nightly with modules off = %v, %v, calls = %v", got, err, host.calls)
	}
	embedded := moduleInfo("embedded", true, false, hook)
	embedded.Bundled = true
	host.modules = []modulehost.ModuleInfo{embedded}
	_, err = newModuleData(host).Nightly(31, time.Now())
	if !errors.Is(err, modulehost.ErrNotRunning) || !strings.Contains(err.Error(), "module embedded") {
		t.Fatalf("stopped embedded module with modules off = %v", err)
	}
}

func TestModuleDataNightlyInvalidResults(t *testing.T) {
	t.Parallel()
	const hook = modproto.HookMaintenanceNightly
	for name, answer := range map[string]json.RawMessage{
		"absent":     nil,
		"null":       json.RawMessage(`{"deleted":null}`),
		"null count": json.RawMessage(`{"deleted":{"valid":1,"jobs":null}}`),
		"empty":      json.RawMessage(`{"deleted":{"valid":1,"":2}}`),
		"negative":   json.RawMessage(`{"deleted":{"valid":1,"invalid":-1}}`),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host := &fakeModuleHost{
				modules: []modulehost.ModuleInfo{moduleInfo("tasks", true, true, hook), moduleInfo("wrong", true, true, hook)},
				answers: map[string]json.RawMessage{
					"wrong": answer,
					"tasks": json.RawMessage(`{"deleted":{"tasks":5,"task_idempotency":0}}`),
				},
			}
			got, err := newModuleData(host).Nightly(31, time.Now())
			want := map[string]int64{"module:tasks:tasks": 5, "module:tasks:task_idempotency": 0}
			if err == nil || !strings.Contains(err.Error(), "module wrong") || !maps.Equal(got, want) {
				t.Fatalf("nightly = %v, %v, want only unbundled counts %v and a provider error", got, err, want)
			}
		})
	}
}

func TestModuleDataRestoreRevision(t *testing.T) {
	t.Parallel()
	goal := moduleInfo("goal", true, true, modproto.HookAgentImport)
	goal.Manifest.AgentFields = []string{modproto.AgentFieldCurrentGoalTaskKey}
	scheduler := moduleInfo("scheduler", true, true, modproto.HookAgentImport)
	scheduler.Bundled = true
	scheduler.Manifest.Permissions = []string{modproto.PermSchedulerCallbacks}
	host := &fakeModuleHost{modules: []modulehost.ModuleInfo{goal, moduleInfo("scripts", true, true, modproto.HookAgentImport)}}
	groups := moduleInfo("groups", true, true, modproto.HookAgentImport)
	groups.Bundled = true
	host.modules = append(host.modules, groups)
	host.modules = append(host.modules, scheduler)
	md := newModuleData(host)
	const original = `{"agent":"clone","old_name":"bot","agent_dir":"/abs/clone","data":{"tables":{}}}`
	const bound = `{"agent":"clone","old_name":"bot","agent_dir":"/abs/clone","data":{"tables":{}},"incarnation":"0123456789abcdef0123456789abcdef"}`
	var req modproto.ImportRequest
	if err := json.Unmarshal([]byte(bound), &req); err != nil {
		t.Fatal(err)
	}
	check := func(name, want string) {
		t.Helper()
		if err := md.Import(name, req); err != nil {
			t.Fatal(err)
		}
		if got, err := json.Marshal(host.bodies[name+" agent.import"]); err != nil || string(got) != want {
			t.Errorf("%s import = %s, %v, want %s", name, got, err, want)
		}
	}
	check("scripts", original)
	check("goal", bound)
	check("groups", bound)
	host.modules[len(host.modules)-2].Bundled = false
	check("groups", original)
	check("scheduler", bound)
	provider := &host.modules[len(host.modules)-1]
	provider.Bundled = false
	check("scheduler", original)
	provider.Bundled = true
	provider.Manifest.Permissions = nil
	check("scheduler", original)
}

func TestModuleDataGoalExportRequiresData(t *testing.T) {
	t.Parallel()
	m := moduleInfo("goals", true, true, modproto.HookAgentExport)
	m.Manifest.AgentFields = []string{modproto.AgentFieldCurrentGoalTaskKey}
	host := &fakeModuleHost{modules: []modulehost.ModuleInfo{m}, answers: map[string]json.RawMessage{}}
	for _, data := range []string{"", "null", " null "} {
		host.answers[m.Name] = json.RawMessage(data)
		if _, err := newModuleData(host).Export("bot"); err == nil || !strings.Contains(err.Error(), m.Name) {
			t.Errorf("missing Goal export %q: %v", data, err)
		}
	}
	host.answers[m.Name] = json.RawMessage(`{}`)
	if got, err := newModuleData(host).Export("bot"); err != nil || string(got[m.Name]) != "{}" {
		t.Fatalf("explicit absence: %s, %v", got[m.Name], err)
	}
}
