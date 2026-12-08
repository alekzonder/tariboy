package modproto_test

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestModprotoImportsOnlyStdlib(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v %v", files, err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if strings.Contains(imp.Path.Value, ".") {
				t.Errorf("%s imports %s, which is not standard library", name, imp.Path.Value)
			}
		}
	}
}

const specManifest = `{
  "name": "scripts",
  "version": "0.117.0",
  "protocol_version": 2,
  "exec": "tariboy-module-scripts",
  "requires": {"core": ">=0.117.0", "modules": {}},
  "permissions": ["mail.send", "agents.read", "agents.runtime", "events.read"],
  "capabilities": ["scripts"],
  "mail": {"senders": ["system:scripts"]},
  "api": {
    "commands": [
      {
        "path": "script.ls",
        "summary": "List an agent's local scripts",
        "args": [{"name": "name", "type": "string", "required": true, "help": "agent name"}],
        "http": {"method": "GET", "path": "/api/agents/{name}/scripts"},
        "result_schema": {"$ref": "#/components/schemas/AgentScriptList"},
        "schemas": {"AgentScriptList": {}, "AgentScript": {}}
      }
    ],
    "groups": [{"path": "script", "summary": "Manage agent scripts"}],
    "raw_routes": [
      {"method": "GET", "path": "/api/agents/{name}/script-runs/{id}/download"}
    ],
    "agent_routes": [
      {"method": "POST", "path": "/tools/script/run", "capability": "scripts"},
      {"method": "GET", "path": "/tools/script/ls", "capability": "scripts"}
    ]
  },
  "agent_bins": [{"name": "tscripts", "exec": "tariboy-scripts"}],
  "hooks": ["agent.export", "agent.import", "data.snapshot", "module.stop"],
  "events": ["agent.removed"],
  "agent_data": [
    {"name": "scripts", "on_remove": "delete", "backup": true},
    {"name": "script_runs", "on_remove": "delete", "backup": true},
    {"name": "script_result_outbox", "on_remove": "delete", "backup": true}
  ],
  "legacy_tables": ["scripts", "script_runs", "script_result_outbox"],
  "ui": {}
}`

func TestManifestSpecExampleRoundTrip(t *testing.T) {
	t.Parallel()
	var m modproto.Manifest
	dec := json.NewDecoder(strings.NewReader(specManifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "scripts" || m.ProtocolVersion != modproto.ProtocolV2 || m.Exec != "tariboy-module-scripts" {
		t.Fatalf("header = %+v", m)
	}
	if m.Requires.Core != ">=0.117.0" || m.Requires.Modules == nil {
		t.Fatalf("requires = %+v", m.Requires)
	}
	if len(m.Permissions) != 4 || m.Permissions[0] != modproto.PermMailSend {
		t.Fatalf("permissions = %v", m.Permissions)
	}
	if len(m.Mail.Senders) != 1 || m.Mail.Senders[0] != "system:scripts" {
		t.Fatalf("mail = %+v", m.Mail)
	}
	cmd := m.API.Commands[0]
	if cmd.Path != "script.ls" || cmd.HTTP == nil || cmd.HTTP.Method != "GET" || cmd.Args[0].Type != modproto.ArgString || !cmd.Args[0].Required {
		t.Fatalf("command = %+v", cmd)
	}
	if cmd.ResultSchema["$ref"] != "#/components/schemas/AgentScriptList" || len(cmd.Schemas) != 2 {
		t.Fatalf("schemas = %v %v", cmd.ResultSchema, cmd.Schemas)
	}
	if m.API.Groups[0].Path != "script" || m.API.RawRoutes[0].Method != "GET" || m.API.AgentRoutes[1].Capability != "scripts" {
		t.Fatalf("api = %+v", m.API)
	}
	if m.AgentBins[0].Name != "tscripts" || m.AgentBins[0].Exec != "tariboy-scripts" {
		t.Fatalf("agent_bins = %+v", m.AgentBins)
	}
	if len(m.Hooks) != 4 || m.Hooks[3] != modproto.HookModuleStop || m.Events[0] != modproto.EventAgentRemoved {
		t.Fatalf("hooks/events = %v %v", m.Hooks, m.Events)
	}
	if len(m.AgentData) != 3 || m.AgentData[0].OnRemove != "delete" || !m.AgentData[0].Backup {
		t.Fatalf("agent_data = %+v", m.AgentData)
	}
	if len(m.LegacyTables) != 3 || string(m.UI) != "{}" {
		t.Fatalf("legacy/ui = %v %s", m.LegacyTables, m.UI)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var again modproto.Manifest
	if err := json.Unmarshal(out, &again); err != nil || again.API.Commands[0].HTTP.Path != cmd.HTTP.Path {
		t.Fatalf("re-decode: %v %+v", err, again)
	}
}

func TestPayloadJSONTags(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal(modproto.ImportRequest{Agent: "a", OldName: "b", AgentDir: "/d", LegacyTables: map[string][]map[string]any{"t": {{"k": 1}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"old_name":"b"`, `"agent_dir":"/d"`, `"legacy_tables"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%s lacks %s", data, want)
		}
	}
	data, _ = json.Marshal(modproto.MailSendRequest{IdempotencyKey: "k"})
	if !strings.Contains(string(data), `"idempotency_key":"k"`) {
		t.Errorf("%s", data)
	}
}
