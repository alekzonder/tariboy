package daemon

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
)

// fakeModuleHost is the plugin host as moduleData sees it.
type fakeModuleHost struct {
	modules []plugins.ModuleInfo
	off     bool
	answers map[string]json.RawMessage // module -> agent.export data
	errs    map[string]error           // module -> hook error
	calls   []string                   // "<module> <hook> <timeout>"
	bodies  map[string]any
}

func (f *fakeModuleHost) Modules() []plugins.ModuleInfo { return f.modules }
func (f *fakeModuleHost) ModulesOff() bool              { return f.off }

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
	return nil
}

func moduleInfo(name string, enabled, running bool, hooks ...string) plugins.ModuleInfo {
	return plugins.ModuleInfo{Name: name, Enabled: enabled, Running: running,
		Manifest: plugins.Manifest{Name: name, ProtocolVersion: modproto.ProtocolV2, Hooks: hooks}}
}

func TestModuleDataExport(t *testing.T) {
	t.Parallel()
	host := &fakeModuleHost{
		modules: []plugins.ModuleInfo{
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
		info plugins.ModuleInfo
		off  bool
		err  error
		want string
	}{
		"disabled":    {info: moduleInfo("scripts", false, false, modproto.HookAgentExport), want: "disabled"},
		"not running": {info: moduleInfo("scripts", true, false, modproto.HookAgentExport), want: "not running"},
		"modules off": {info: moduleInfo("scripts", true, false, modproto.HookAgentExport), off: true, want: "--modules=off"},
		"stopped meanwhile": {info: moduleInfo("scripts", true, true, modproto.HookAgentExport),
			err: plugins.ErrNotRunning, want: "not running"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			host := &fakeModuleHost{modules: []plugins.ModuleInfo{tc.info}, off: tc.off, errs: map[string]error{"scripts": tc.err}}
			_, err := newModuleData(host).Export("bot")
			var ue api.UserError
			if !errors.As(err, &ue) || ue.Code != "module_unavailable" || ue.Status != 409 {
				t.Fatalf("export = %#v", err)
			}
			for _, want := range []string{"module scripts", tc.want, "plugin enable scripts", "plugin rm scripts"} {
				if !strings.Contains(ue.Msg, want) {
					t.Errorf("message %q does not contain %q", ue.Msg, want)
				}
			}
		})
	}
	host := &fakeModuleHost{modules: []plugins.ModuleInfo{moduleInfo("scripts", true, true, modproto.HookAgentExport)},
		errs: map[string]error{"scripts": errors.New("boom")}}
	_, err := newModuleData(host).Export("bot")
	var ue api.UserError
	if err == nil || errors.As(err, &ue) || !strings.Contains(err.Error(), "module scripts") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("hook error = %v", err)
	}
}

func TestModuleDataImportAndAvailable(t *testing.T) {
	t.Parallel()
	host := &fakeModuleHost{modules: []plugins.ModuleInfo{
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
	withData := func(info plugins.ModuleInfo, names ...string) plugins.ModuleInfo {
		for _, n := range names {
			info.Manifest.AgentData = append(info.Manifest.AgentData, modproto.AgentData{Name: n, OnRemove: "delete"})
		}
		return info
	}
	host := &fakeModuleHost{modules: []plugins.ModuleInfo{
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
