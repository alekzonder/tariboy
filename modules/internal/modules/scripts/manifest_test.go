package scripts

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// scriptCommandPaths are the nine operator commands the module takes over.
var scriptCommandPaths = []string{"script.ls", "script.run", "script.schedule", "script.rerun", "script.runs",
	"script.run-get", "script.logs", "script.cancel", "script.rm"}

// parsedManifest passes the module's manifest through JSON and the daemon's
// manifest parser, as an installation reads module.json.
func parsedManifest(t *testing.T) modulehost.Manifest {
	t.Helper()
	raw, err := json.Marshal(Manifest("0.116.0"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := modulehost.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	return m
}

func TestManifestDeclaresTheModule(t *testing.T) {
	t.Parallel()
	m := parsedManifest(t)
	if m.Name != "scripts" || m.Version != "0.116.0" || m.ProtocolVersion != modproto.ProtocolV2 || m.Exec != "tariboy-module-scripts" {
		t.Fatalf("identity = %s %s %d %s", m.Name, m.Version, m.ProtocolVersion, m.Exec)
	}
	if m.Requires.Core != ">=0.116.0" {
		t.Fatalf("requires.core = %q", m.Requires.Core)
	}
	checks := []struct {
		what      string
		got, want []string
	}{
		{"permissions", m.Permissions, []string{"mail.send", "agents.read", "agents.runtime", "events.read"}},
		{"capabilities", m.Capabilities, []string{"scripts"}},
		{"senders", m.Mail.Senders, []string{"system:scripts"}},
		{"legacy key prefixes", m.Mail.LegacyKeyPrefixes, []string{"script-result:"}},
		{"hooks", m.Hooks, []string{"agent.export", "agent.import", "data.snapshot", "module.stop"}},
		{"events", m.Events, []string{"agent.removed"}},
		{"legacy tables", m.LegacyTables, []string{"scripts", "script_runs", "script_result_outbox"}},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.what, c.got, c.want)
		}
	}
	wantData := []modproto.AgentData{{Name: "scripts", OnRemove: "delete", Backup: true},
		{Name: "script_runs", OnRemove: "delete", Backup: true}, {Name: "script_result_outbox", OnRemove: "delete", Backup: true}}
	if !reflect.DeepEqual(m.AgentData, wantData) {
		t.Errorf("agent_data = %+v", m.AgentData)
	}
	if !reflect.DeepEqual(m.AgentBins, []modproto.AgentBin{{Name: "tscripts", Exec: "tariboy-scripts"}}) {
		t.Errorf("agent_bins = %+v", m.AgentBins)
	}
	if !reflect.DeepEqual(m.API.RawRoutes, []modproto.Route{{Method: "GET", Path: "/api/agents/{name}/script-runs/{id}/download"}}) {
		t.Errorf("raw routes = %+v", m.API.RawRoutes)
	}
	wantAgent := []string{"POST /tools/script/run", "POST /tools/script/schedule", "POST /tools/script/rerun", "GET /tools/script/ls",
		"GET /tools/script/runs/{id}", "GET /tools/script/logs/{id}", "POST /tools/script/cancel", "POST /tools/script/rm"}
	var gotAgent []string
	for _, r := range m.API.AgentRoutes {
		if r.Capability != "scripts" {
			t.Errorf("agent route %s capability = %q", r.Path, r.Capability)
		}
		gotAgent = append(gotAgent, r.Method+" "+r.Path)
	}
	if !reflect.DeepEqual(gotAgent, wantAgent) {
		t.Errorf("agent routes = %v", gotAgent)
	}
}

// contractGolden holds every field of the nine commands as the gateway
// registers them. It started as the daemon's own script commands: until the
// switch-over this test compared the manifest with commands.BuildRegistry().
const contractGolden = "testdata/commands_contract.golden.json"

// commandContract is every field of a registry command except what the
// gateway sets itself (the handler and the module name).
type commandContract struct {
	Path, Summary, Help string
	Args                []registry.Arg
	ResultSchema        map[string]any
	Schemas             map[string]map[string]any
	HTTP                *registry.HTTPRoute
	MaxBodyBytes        int64
	AbsPathArgs         []string
	HasLocal, HasExit   bool
	FollowFlag          string
	HasFollow           bool
	CLIHidden           bool
}

func comparableCommand(c dispatch.Command) commandContract {
	out := commandContract{Path: c.Path, Summary: c.Summary, Help: c.Help, Args: c.Args, ResultSchema: c.ResultSchema,
		Schemas: c.Schemas, HTTP: c.HTTP, AbsPathArgs: c.AbsPathArgs, HasLocal: c.Local != nil, HasExit: c.ExitCodeFrom != nil,
		FollowFlag: c.FollowFlag, HasFollow: c.Follow != nil, CLIHidden: c.CLIHidden}
	if c.HTTP != nil {
		out.MaxBodyBytes = c.HTTP.MaxBodyBytes
	}
	return out
}

// TestManifestCommandsMatchTheGolden converts the manifest the way the
// gateway does and compares every field of the nine commands, and the group,
// with the golden file: arguments (names, flags, types, required, help),
// summary, route and result schema with its components.
func TestManifestCommandsMatchTheGolden(t *testing.T) {
	t.Parallel()
	cmds, groups, err := gateway.RegistryCommands(parsedManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(groups, []registry.Group{{Path: "script", Summary: "Manage agent background scripts"}}) {
		t.Fatalf("groups = %+v", groups)
	}
	got := map[string]json.RawMessage{}
	var paths []string
	for _, c := range cmds {
		paths = append(paths, c.Path)
		got[c.Path] = json.RawMessage(jsonText(t, comparableCommand(c)))
	}
	checkGolden(t, contractGolden, got)
	slices.Sort(paths)
	want := slices.Clone(scriptCommandPaths)
	slices.Sort(want)
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("commands = %v, want %v", paths, want)
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestManifestOpenAPIEqualsTheSnapshot serves the OpenAPI document of a
// registry holding only the module's commands and compares each of their
// operations, and every component schema they declare, with the committed
// snapshot of the daemon.
func TestManifestOpenAPIEqualsTheSnapshot(t *testing.T) {
	t.Parallel()
	cmds, groups, err := gateway.RegistryCommands(parsedManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	reg := dispatch.New()
	for _, g := range groups {
		if err := reg.RegisterGroup(g.Path, g.Summary); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range cmds {
		if err := reg.Register(c); err != nil {
			t.Fatal(err)
		}
	}
	server := api.NewServer(reg, &dispatch.Ctx{Version: "snapshot", Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	w := httptest.NewRecorder()
	server.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/openapi.json", nil))
	var served struct {
		Result openAPIDoc `json:"result"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &served); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../core/commands/testdata/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var snapshot openAPIDoc
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	operations := 0
	for path, methods := range served.Result.Paths {
		for method, op := range methods {
			want, ok := snapshot.Paths[path][method]
			if !ok {
				t.Errorf("%s %s is not in the snapshot", method, path)
				continue
			}
			if jsonText(t, op) != jsonText(t, want) {
				t.Errorf("%s %s:\n module:   %s\n snapshot: %s", method, path, jsonText(t, op), jsonText(t, want))
			}
			operations++
		}
	}
	if operations != len(scriptCommandPaths) {
		t.Fatalf("operations = %d, want %d", operations, len(scriptCommandPaths))
	}
	for name, schema := range served.Result.Components.Schemas {
		want, ok := snapshot.Components.Schemas[name]
		if !ok {
			t.Errorf("component %s is not in the snapshot", name)
			continue
		}
		if jsonText(t, schema) != jsonText(t, want) {
			t.Errorf("component %s:\n module:   %s\n snapshot: %s", name, jsonText(t, schema), jsonText(t, want))
		}
	}
	for _, name := range []string{"AgentScript", "AgentScriptRun", "AgentScriptList", "AgentScriptStarted",
		"AgentScriptRunList", "AgentScriptRunLog", "AgentScriptCancelResult", "AgentScriptRemoveResult"} {
		if _, ok := served.Result.Components.Schemas[name]; !ok {
			t.Errorf("component %s missing", name)
		}
	}
}

type openAPIDoc struct {
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]json.RawMessage `json:"schemas"`
	} `json:"components"`
}

// TestManifestCommandRoutesAreServed checks that every command of the
// manifest is served at POST /commands/<path>.
func TestManifestCommandRoutesAreServed(t *testing.T) {
	t.Parallel()
	h := New(Config{Version: "0.116.0"}).Handler()
	for _, p := range scriptCommandPaths {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/commands/"+p, strings.NewReader(`{"params":{}}`)))
		if w.Code == 404 {
			t.Errorf("%s is not served: %s", p, w.Body.String())
		}
	}
}
