package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// moduleManifest is a protocol 2 manifest with one command, name.ls, in the
// group name.
func moduleManifest(name string) modulemanifest.Manifest {
	return modulemanifest.Manifest{
		Name: name, Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "mod",
		Capabilities: []string{name},
		API: modproto.API{
			Commands: []modproto.Command{{
				Path: name + ".ls", Summary: "List items",
				Args:         []modproto.Arg{{Name: "name", Type: modproto.ArgString, Required: true}},
				HTTP:         &modproto.HTTPRoute{Method: "GET", Path: "/api/" + name + "/{name}/items"},
				ResultSchema: map[string]any{"$ref": "#/components/schemas/Items"},
				Schemas:      map[string]map[string]any{"Items": {"type": "object"}},
			}},
			Groups: []modproto.Group{{Path: name, Summary: "Module commands"}},
		},
	}
}

// installModule writes m as an installed version of its module under
// modulesDir; active marks the version active.
func installModule(t *testing.T, modulesDir string, m modulemanifest.Manifest, active bool) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return installRaw(t, modulesDir, m.Name, m.Version, raw, active)
}

func installRaw(t *testing.T, modulesDir, name, version string, manifest []byte, active bool) string {
	t.Helper()
	dir := filepath.Join(modulesDir, name, version)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if active {
		if err := os.WriteFile(filepath.Join(modulesDir, name, "active-version"), []byte(version+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(modulesDir, name)
}

func TestLoadModuleCommandsRegistersActiveModules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installModule(t, dir, moduleManifest("alpha"), true)
	reg := registry.New[*Ctx]()
	if err := LoadModuleCommands(reg, dir); err != nil {
		t.Fatal(err)
	}
	c, ok := reg.Get("alpha.ls")
	if !ok || c.Module != "alpha" || c.HTTP == nil || c.HTTP.Path != "/api/alpha/{name}/items" {
		t.Fatalf("alpha.ls = %+v, %v", c, ok)
	}
	if summary, ok := reg.Group("alpha"); !ok || summary != "Module commands" {
		t.Fatalf("group alpha = %q, %v", summary, ok)
	}
}

// A module command goes to the daemon over the normal transport.
func TestLoadedModuleCommandCallsTheDaemon(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installModule(t, dir, moduleManifest("alpha"), true)
	reg := registry.New[*Ctx]()
	if err := LoadModuleCommands(reg, dir); err != nil {
		t.Fatal(err)
	}
	call := &recordingCaller{answer: `{"items":[]}`}
	var out, errOut bytes.Buffer
	if code := Run(context.Background(), reg, []string{"alpha", "ls", "bob", "--json"}, call, nil, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if call.method != "GET" || call.path != "/api/alpha/bob/items" {
		t.Fatalf("called %s %s", call.method, call.path)
	}
}

func TestLoadModuleCommandsSkipsInactiveModules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installModule(t, dir, moduleManifest("noactive"), false)
	disabled := installModule(t, dir, moduleManifest("off"), true)
	if err := os.WriteFile(filepath.Join(disabled, "disabled"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	v1 := moduleManifest("legacy")
	v1.ProtocolVersion = modulemanifest.ProtocolVersion
	v1.API, v1.Capabilities, v1.Types = modproto.API{}, nil, []string{"tool"}
	installModule(t, dir, v1, true)
	if err := os.WriteFile(filepath.Join(dir, "stray-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	reg := registry.New[*Ctx]()
	if err := LoadModuleCommands(reg, dir); err != nil {
		t.Fatal(err)
	}
	if n := len(reg.Commands()); n != 0 {
		t.Fatalf("registered %d commands, want none: %+v", n, reg.Commands())
	}
}

func TestLoadModuleCommandsWithoutPluginsDir(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		reg := registry.New[*Ctx]()
		if err := LoadModuleCommands(reg, dir); err != nil {
			t.Fatalf("%q: %v", dir, err)
		}
		if len(reg.Commands()) != 0 {
			t.Fatalf("%q registered commands", dir)
		}
	}
}

// A broken module is reported and skipped; the others still load.
func TestLoadModuleCommandsSkipsBrokenModules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	installRaw(t, dir, "broken", "1.0.0", []byte("{not json"), true)
	installModule(t, dir, moduleManifest("good"), true)
	clash := moduleManifest("clash")
	clash.API.Commands[0].Path = "core.ls"
	clash.API.Groups = nil
	installModule(t, dir, clash, true)
	reg := registry.New[*Ctx]()
	if err := reg.Register(Command{Path: "core.ls", Summary: "core", HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/core"},
		Handler: func(*Ctx, registry.Request) (any, error) { return nil, nil }}); err != nil {
		t.Fatal(err)
	}
	err := LoadModuleCommands(reg, dir)
	if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "clash") {
		t.Fatalf("err = %v, want broken and clash reported", err)
	}
	if _, ok := reg.Get("good.ls"); !ok {
		t.Fatal("the good module was not loaded")
	}
	if c, _ := reg.Get("core.ls"); c.Module != "" {
		t.Fatalf("a module replaced a core command: %+v", c)
	}
}

// recordingCaller records the one call it gets and answers with answer.
type recordingCaller struct {
	method, path string
	answer       string
}

func (c *recordingCaller) Call(method, path string, _ any) (json.RawMessage, error) {
	c.method, c.path = method, path
	return json.RawMessage(c.answer), nil
}

func TestRegisterModuleWorkflowCLI(t *testing.T) {
	t.Parallel()
	m := moduleManifest("tasks")
	m.API.Commands[0].CLIHidden = true
	for _, verb := range []string{"validate", "build"} {
		cmd := m.API.Commands[0]
		cmd.Path = "workflow." + verb
		cmd.CLIHidden = false
		cmd.Args = []modproto.Arg{{Name: "path", Flag: "path", Type: modproto.ArgString}}
		cmd.HTTP = &modproto.HTTPRoute{Method: "POST", Path: "/api/workflow-images/" + verb}
		m.API.Commands = append(m.API.Commands, cmd)
	}
	local := registry.New[*Ctx]()
	if err := RegisterModule(local, m, DecorateWorkflowCLI); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	installModule(t, dir, m, true)
	if err := LoadModuleCommands(local, dir, m.Name); err != nil {
		t.Fatal(err)
	}
	disk := registry.New[*Ctx]()
	if err := LoadModuleCommands(disk, dir); err != nil {
		t.Fatal(err)
	}
	for _, want := range m.API.Commands {
		for _, reg := range []*Registry{local, disk} {
			cmd, ok := reg.Get(want.Path)
			if !ok || cmd.Module != m.Name || cmd.CLIHidden != want.CLIHidden ||
				cmd.HTTP == nil || cmd.HTTP.Method != want.HTTP.Method || cmd.HTTP.Path != want.HTTP.Path ||
				!reflect.DeepEqual(cmd.ResultSchema, want.ResultSchema) || !reflect.DeepEqual(cmd.Schemas, want.Schemas) {
				t.Fatalf("changed module command %s: %+v", want.Path, cmd)
			}
			validate := reg == local && want.Path == "workflow.validate"
			build := reg == local && want.Path == "workflow.build"
			var paths []string
			if validate || build {
				paths = []string{"path"}
			}
			if !slices.Equal(cmd.AbsPathArgs, paths) || (cmd.Local != nil) != build || (cmd.ExitCodeFrom != nil) != validate {
				t.Fatalf("wrong CLI behavior for %s (local=%t): %+v", want.Path, reg == local, cmd)
			}
			if validate {
				for raw, code := range map[string]int{`{"valid":false}`: 1, `{"valid":true}`: 0, `{}`: 0, `{"valid":null}`: 0} {
					if got := cmd.ExitCodeFrom(json.RawMessage(raw)); got != code {
						t.Errorf("%s exit = %d, want %d", raw, got, code)
					}
				}
			}
		}
	}
}

func TestOfflineModuleValidationAndRollback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bad := moduleManifest("bad")
	bad.API.Commands[0].ResultSchema = nil
	installModule(t, dir, bad, true)
	clash := moduleManifest("clash")
	duplicate := clash.API.Commands[0]
	duplicate.Path = "alpha.ls"
	clash.API.Commands = append(clash.API.Commands, duplicate)
	installModule(t, dir, clash, true)
	installModule(t, dir, moduleManifest("alpha"), true)
	reg := registry.New[*Ctx]()
	err := LoadModuleCommands(reg, dir)
	if err == nil || !strings.Contains(err.Error(), "result_schema") || !strings.Contains(err.Error(), "alpha.ls") {
		t.Fatalf("want schema and conflict errors, got %v", err)
	}
	if cmds := reg.Commands(); len(cmds) != 1 || cmds[0].Module != "alpha" {
		t.Fatalf("commands after rollback: %+v", cmds)
	}
	if groups := reg.Groups(); len(groups) != 1 || groups[0].Path != "alpha" {
		t.Fatalf("groups after rollback: %+v", groups)
	}
}

func TestModuleCommandCannotReplaceGroup(t *testing.T) {
	t.Parallel()
	reg := registry.New[*Ctx]()
	if err := reg.RegisterGroup("core", "Existing"); err != nil {
		t.Fatal(err)
	}
	m := moduleManifest("alpha")
	m.API.Commands[0].Path = "core"
	if err := RegisterModule(reg, m, nil); err == nil || len(reg.Commands()) != 0 || len(reg.Groups()) != 1 {
		t.Fatalf("failed to roll back conflict: %v", err)
	}
}

func TestConflictingActionContributionRollsBack(t *testing.T) {
	t.Parallel()
	reg := registry.New[*Ctx]()
	one := modulemanifest.OperatorCommand{Path: "one", Summary: "One", Action: "one"}
	c := modulemanifest.Contribution{Name: "weather", Commands: []modulemanifest.OperatorCommand{one, one}}
	err := mergeContributions(reg, nil, []modulemanifest.Contribution{c}, &fakeCaller{}, nil)
	if err == nil || len(reg.Groups())+len(reg.Commands()) != 0 {
		t.Fatalf("partial registration after conflict: %v", err)
	}
}

func TestProviderConflictRejectsBothSurfaces(t *testing.T) {
	t.Parallel()
	reg := registry.New[*Ctx]()
	if err := reg.RegisterGroup("core", "Existing"); err != nil {
		t.Fatal(err)
	}
	sets := []modulemanifest.CommandSet{{Name: "weather", Groups: []modproto.Group{{Path: "core", Summary: "Clash"}}}}
	actions := []modulemanifest.Contribution{{Name: "weather", Commands: []modulemanifest.OperatorCommand{{Path: "now", Summary: "Forecast", Action: "now"}}}}
	err := mergeContributions(reg, sets, actions, &fakeCaller{}, nil)
	if err == nil || len(reg.Groups()) != 1 || len(reg.Commands()) != 0 {
		t.Fatalf("partial registration after conflict: %v", err)
	}
}

func TestProviderOwnGroupWithSettingsAndActions(t *testing.T) {
	t.Parallel()
	m := moduleManifest("weather")
	extension := m.API.Commands[0]
	extension.Path = "agent.weather"
	extension.HTTP = &modproto.HTTPRoute{Method: "GET", Path: "/api/agent-weather/{name}"}
	m.API.Commands = append(m.API.Commands, extension)
	sets := []modulemanifest.CommandSet{{Name: m.Name, Groups: m.API.Groups, Commands: m.API.Commands}}
	c := modulemanifest.Contribution{Name: m.Name, Settings: &modulemanifest.SettingsContribution{Title: "Weather"}}
	for _, action := range []string{"", "now", "ls"} {
		reg := registry.New[*Ctx]()
		if err := reg.RegisterGroup("agent", "Agents"); err != nil {
			t.Fatal(err)
		}
		if action != "" {
			c.Commands = []modulemanifest.OperatorCommand{{Path: action, Summary: "Forecast", Action: action}}
		}
		err := mergeContributions(reg, sets, []modulemanifest.Contribution{c}, &fakeCaller{}, nil)
		if action == "ls" {
			if err == nil || len(reg.Groups()) != 1 || len(reg.Commands()) != 0 {
				t.Fatal("action conflict left partial registration")
			}
			continue
		}
		summary, _ := reg.Group(m.Name)
		_, api := reg.Get("weather.ls")
		_, now := reg.Get("weather.now")
		if err != nil || summary != m.API.Groups[0].Summary || !api || now != (action == "now") {
			t.Errorf("action %q groups %v commands %v error %v", action, reg.Groups(), reg.Commands(), err)
		}
	}
}
