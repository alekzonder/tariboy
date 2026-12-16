package modulehost

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// specManifest is the example manifest of the core and modules design.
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

func specModule(t *testing.T) Manifest {
	t.Helper()
	m, err := ParseManifest([]byte(specManifest))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func validServiceRoute() modproto.ServiceRoute {
	return modproto.ServiceRoute{
		Name:          "metrics.snapshot",
		Summary:       "Read a metrics snapshot",
		RequestSchema: map[string]any{"$ref": "#/components/schemas/MetricsRequest"},
		ResultSchema:  map[string]any{"$ref": "#/components/schemas/MetricsResult"},
		Schemas: map[string]map[string]any{
			"MetricsRequest": {"type": "object"},
			"MetricsResult":  {"type": "object"},
		},
	}
}

func TestSpecManifestParsesAndValidates(t *testing.T) {
	t.Parallel()
	m := specModule(t)
	if err := m.Validate(); err != nil {
		t.Fatalf("spec manifest rejected: %v", err)
	}
	if !m.IsModule() || !m.HasHook(modproto.HookModuleStop) || m.HasHook("nope") ||
		!m.HasPermission(modproto.PermMailSend) || m.HasPermission("nope") {
		t.Fatalf("helpers wrong for %+v", m)
	}
	if len(m.Types) != 0 || len(m.API.Commands) != 1 || len(m.AgentBins) != 1 || len(m.AgentData) != 3 {
		t.Fatalf("manifest = %+v", m)
	}
}

func TestManifestV2Rejects(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*Manifest){
		"unknown permission":  func(m *Manifest) { m.Permissions = append(m.Permissions, "disk.format") },
		"unknown hook":        func(m *Manifest) { m.Hooks = []string{"agent.explode"} },
		"unknown event":       func(m *Manifest) { m.Events = []string{"agent.exploded"} },
		"unknown agent field": func(m *Manifest) { m.AgentFields = []string{"goal_enabled"} },
		"duplicate agent field": func(m *Manifest) {
			m.AgentFields = []string{modproto.AgentFieldCurrentGoalTaskKey, modproto.AgentFieldCurrentGoalTaskKey}
		},
		"sender not system":        func(m *Manifest) { m.Mail.Senders = []string{"agent:alice"} },
		"sender uppercase":         func(m *Manifest) { m.Mail.Senders = []string{"system:Scripts"} },
		"senders without send":     func(m *Manifest) { m.Permissions = []string{modproto.PermAgentsRead} },
		"send flag without perm":   func(m *Manifest) { m.Permissions = nil; m.Mail = MailCaps{Send: true} },
		"prefix without send":      func(m *Manifest) { m.Permissions = nil; m.Mail = MailCaps{LegacyKeyPrefixes: []string{"a:"}} },
		"prefix empty":             func(m *Manifest) { m.Mail.LegacyKeyPrefixes = []string{""} },
		"prefix without colon":     func(m *Manifest) { m.Mail.LegacyKeyPrefixes = []string{"script"} },
		"command without path":     func(m *Manifest) { m.API.Commands[0].Path = "" },
		"command without summary":  func(m *Manifest) { m.API.Commands[0].Summary = "" },
		"command without http":     func(m *Manifest) { m.API.Commands[0].HTTP = nil },
		"command http outside api": func(m *Manifest) { m.API.Commands[0].HTTP.Path = "/x/scripts" },
		"command no result schema": func(m *Manifest) { m.API.Commands[0].ResultSchema = nil },
		"command schema no ref":    func(m *Manifest) { m.API.Commands[0].ResultSchema = map[string]any{"type": "object"} },
		"command bad arg type":     func(m *Manifest) { m.API.Commands[0].Args[0].Type = "float" },
		"negative max body bytes":  func(m *Manifest) { m.API.Commands[0].HTTP.MaxBodyBytes = -1 },
		"stream route not GET":     func(m *Manifest) { m.API.RawRoutes[0].Method, m.API.RawRoutes[0].Stream = "POST", true },
		"stream route subtree":     func(m *Manifest) { m.API.RawRoutes[0].Path, m.API.RawRoutes[0].Stream = "/api/scripts/ws/", true },
		"agent route outside":      func(m *Manifest) { m.API.AgentRoutes[0].Path = "/api/script/run" },
		"agent route no cap":       func(m *Manifest) { m.API.AgentRoutes[0].Capability = "other" },
		"raw route outside api":    func(m *Manifest) { m.API.RawRoutes[0].Path = "/tools/x" },
		"raw route dot segments":   func(m *Manifest) { m.API.RawRoutes[0].Path = "/api/../x" },
		"agent bin abs exec":       func(m *Manifest) { m.AgentBins[0].Exec = "/bin/sh" },
		"agent bin escaping exec":  func(m *Manifest) { m.AgentBins[0].Exec = "../sh" },
		"agent data keep":          func(m *Manifest) { m.AgentData[0].OnRemove = "keep" },
		"unknown protocol":         func(m *Manifest) { m.ProtocolVersion = 3 },
		"command array no item ref": func(m *Manifest) {
			m.API.Commands[0].ResultSchema = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
		},
	}
	for name, mutate := range cases {
		m := specModule(t)
		mutate(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: expected validation error, got nil", name)
		}
	}
}

func TestManifestV2Accepts(t *testing.T) {
	t.Parallel()
	m := specModule(t)
	m.Mail.LegacyKeyPrefixes = []string{"script:"}
	m.Types = []string{"tool"}
	m.Permissions = append(m.Permissions, modproto.PermAgentsFields)
	m.AgentFields = []string{modproto.AgentFieldCurrentGoalTaskKey}
	if err := m.Validate(); err != nil {
		t.Fatalf("rejected: %v", err)
	}
}

func TestManifestV2ServiceRouteAcceptedByExternalModule(t *testing.T) {
	t.Parallel()
	m := Manifest{
		Name: "ext", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh",
		API: modproto.API{ServiceRoutes: []modproto.ServiceRoute{validServiceRoute()}},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("external service route rejected: %v", err)
	}
	if err := CheckPermissions(m, false); err != nil {
		t.Fatalf("external service route needs a permission: %v", err)
	}
}

func TestManifestV2ServiceRouteValidation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		mutate  func(*Manifest)
		wantErr string
	}{
		{"duplicate names", func(m *Manifest) {
			m.API.ServiceRoutes = append(m.API.ServiceRoutes, validServiceRoute())
		}, `service route "metrics.snapshot" more than once`},
		{"one-part name", func(m *Manifest) {
			m.API.ServiceRoutes[0].Name = "snapshot"
		}, `invalid service route name "snapshot"`},
		{"uppercase name", func(m *Manifest) {
			m.API.ServiceRoutes[0].Name = "Metrics.snapshot"
		}, `invalid service route name "Metrics.snapshot"`},
		{"missing summary", func(m *Manifest) {
			m.API.ServiceRoutes[0].Summary = ""
		}, `service route "metrics.snapshot" has no summary`},
		{"missing request ref", func(m *Manifest) {
			m.API.ServiceRoutes[0].RequestSchema = map[string]any{"type": "object"}
		}, `needs a request_schema with $ref`},
		{"missing result ref", func(m *Manifest) {
			m.API.ServiceRoutes[0].ResultSchema = map[string]any{"type": "object"}
		}, `needs a result_schema with $ref`},
	}
	for _, tc := range cases {
		m := specModule(t)
		m.API.ServiceRoutes = []modproto.ServiceRoute{validServiceRoute()}
		tc.mutate(&m)
		err := m.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: error = %v, want one containing %q", tc.name, err, tc.wantErr)
		}
	}
}

// A raw route's stream flag and a command route's max_body_bytes survive
// ParseManifest; both are optional and absent by default.
func TestManifestV2StreamAndBodyLimitRoundTrip(t *testing.T) {
	t.Parallel()
	if m := specModule(t); m.API.RawRoutes[0].Stream || m.API.Commands[0].HTTP.MaxBodyBytes != 0 {
		t.Fatalf("defaults = %+v %+v", m.API.RawRoutes[0], m.API.Commands[0].HTTP)
	}
	src := specModule(t)
	src.API.RawRoutes = append(src.API.RawRoutes, modproto.Route{Method: "GET", Path: "/api/scripts/ws", Stream: true})
	src.API.Commands[0].HTTP.MaxBodyBytes = 524288
	b, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"stream":true`, `"max_body_bytes":524288`} {
		if !strings.Contains(string(b), field) {
			t.Fatalf("manifest JSON lacks %s: %s", field, b)
		}
	}
	m, err := ParseManifest(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("rejected: %v", err)
	}
	if !m.API.RawRoutes[1].Stream || m.API.RawRoutes[0].Stream || m.API.Commands[0].HTTP.MaxBodyBytes != 524288 {
		t.Fatalf("round trip = %+v %+v", m.API.RawRoutes, m.API.Commands[0].HTTP)
	}
}

func TestManifestV1RejectsV2Sections(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*Manifest){
		"permissions":    func(m *Manifest) { m.Permissions = []string{modproto.PermMailSend} },
		"capabilities":   func(m *Manifest) { m.Capabilities = []string{"x"} },
		"requires":       func(m *Manifest) { m.Requires.Core = ">=1" },
		"api":            func(m *Manifest) { m.API.RawRoutes = []modproto.Route{{Method: "GET", Path: "/api/x"}} },
		"service routes": func(m *Manifest) { m.API.ServiceRoutes = []modproto.ServiceRoute{validServiceRoute()} },
		"agent bins":     func(m *Manifest) { m.AgentBins = []modproto.AgentBin{{Name: "x", Exec: "x"}} },
		"hooks":          func(m *Manifest) { m.Hooks = []string{modproto.HookModuleStop} },
		"events":         func(m *Manifest) { m.Events = []string{modproto.EventAgentRemoved} },
		"agent fields":   func(m *Manifest) { m.AgentFields = []string{modproto.AgentFieldCurrentGoalTaskKey} },
		"agent data":     func(m *Manifest) { m.AgentData = []modproto.AgentData{{Name: "x", OnRemove: "delete"}} },
		"tables":         func(m *Manifest) { m.LegacyTables = []string{"x"} },
		"ui":             func(m *Manifest) { m.UI = json.RawMessage(`{}`) },
		"senders":        func(m *Manifest) { m.Mail.Senders = []string{"system:x"} },
		"prefixes":       func(m *Manifest) { m.Mail.LegacyKeyPrefixes = []string{"x:"} },
	}
	for name, mutate := range cases {
		m, _ := ParseManifest([]byte(goodManifest))
		mutate(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: expected validation error, got nil", name)
		}
	}
}

func TestHandshakeFollowsManifestProtocol(t *testing.T) {
	t.Parallel()
	m := specModule(t)
	if err := (Handshake{Name: "scripts", ProtocolVersion: 2}).Validate(m); err != nil {
		t.Fatalf("protocol 2 handshake rejected: %v", err)
	}
	if err := (Handshake{Name: "scripts", ProtocolVersion: 1}).Validate(m); err == nil {
		t.Fatal("protocol 1 handshake for a protocol 2 manifest should reject")
	}
}

func TestModprotoManifestParses(t *testing.T) {
	t.Parallel()
	src := modproto.Manifest{
		Name: "scripts", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "mod",
		Description:  "d",
		Requires:     modproto.Requires{Core: ">=0.1.0", Modules: map[string]string{"other": ">=1"}},
		Permissions:  []string{modproto.PermMailSend, modproto.PermEventsRead, modproto.PermAgentsFields},
		AgentFields:  []string{modproto.AgentFieldCurrentGoalTaskKey},
		Capabilities: []string{"scripts"},
		Mail:         modproto.MailV2{Senders: []string{"system:scripts"}, LegacyKeyPrefixes: []string{"script:"}},
		API: modproto.API{
			Commands: []modproto.Command{{
				Path: "script.ls", Summary: "s", Args: []modproto.Arg{{Name: "n", Type: modproto.ArgString}},
				HTTP:         &modproto.HTTPRoute{Method: "GET", Path: "/api/x"},
				ResultSchema: map[string]any{"$ref": "#/components/schemas/X"},
				Schemas:      map[string]map[string]any{"X": {}},
			}},
			Groups:      []modproto.Group{{Path: "script", Summary: "g"}},
			RawRoutes:   []modproto.Route{{Method: "GET", Path: "/api/raw"}},
			AgentRoutes: []modproto.AgentRoute{{Method: "GET", Path: "/tools/x", Capability: "scripts"}},
		},
		AgentBins:    []modproto.AgentBin{{Name: "tscripts", Exec: "bin"}},
		Hooks:        []string{modproto.HookAgentExport},
		Events:       []string{modproto.EventAgentRemoved},
		AgentData:    []modproto.AgentData{{Name: "scripts", OnRemove: "delete", Backup: true}},
		LegacyTables: []string{"scripts"},
		UI:           json.RawMessage(`{}`),
	}
	b, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("modproto manifest rejected: %v", err)
	}
	checks := []struct {
		name      string
		got, want any
	}{
		{"requires", m.Requires, src.Requires}, {"permissions", m.Permissions, src.Permissions},
		{"agent fields", m.AgentFields, src.AgentFields},
		{"capabilities", m.Capabilities, src.Capabilities}, {"senders", m.Mail.Senders, src.Mail.Senders},
		{"prefixes", m.Mail.LegacyKeyPrefixes, src.Mail.LegacyKeyPrefixes}, {"api", m.API, src.API},
		{"agent bins", m.AgentBins, src.AgentBins}, {"hooks", m.Hooks, src.Hooks}, {"events", m.Events, src.Events},
		{"agent data", m.AgentData, src.AgentData}, {"tables", m.LegacyTables, src.LegacyTables},
		{"ui", string(m.UI), string(src.UI)},
	}
	for _, c := range checks {
		if !reflect.DeepEqual(c.got, c.want) {
			t.Errorf("%s = %#v, want %#v", c.name, c.got, c.want)
		}
	}
}

// A raw route whose path ends in / is a subtree pattern and stays valid unless
// it is a stream route: the mux redirects /api/scripts/files to it and repeats
// the query, token included.
func TestManifestV2SubtreeRawRouteWithoutStream(t *testing.T) {
	t.Parallel()
	m := specModule(t)
	m.API.RawRoutes[0].Path = "/api/scripts/files/"
	if err := m.Validate(); err != nil {
		t.Fatalf("rejected: %v", err)
	}
}

// ManifestOf reads a module's manifest from code as ParseManifest reads its
// module.json.
func TestManifestOfReadsAModuleManifestAsItsJSON(t *testing.T) {
	t.Parallel()
	src := modproto.Manifest{
		Name: "embed", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2,
		Capabilities: []string{"embed"},
		API: modproto.API{
			Groups:   []modproto.Group{{Path: "embed", Summary: "Embedded"}},
			Commands: []modproto.Command{{Path: "embed.ping", Summary: "Ping", HTTP: &modproto.HTTPRoute{Method: "GET", Path: "/api/embed/ping", MaxBodyBytes: 16}}},
		},
	}
	m, err := ManifestOf(src)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "embed" || m.ProtocolVersion != modproto.ProtocolV2 || len(m.Capabilities) != 1 ||
		len(m.API.Groups) != 1 || len(m.API.Commands) != 1 || m.API.Commands[0].HTTP.MaxBodyBytes != 16 {
		t.Fatalf("manifest = %+v", m)
	}
}

// mailKindsModule is a protocol 2 manifest that declares the letter kind
// task.question with a reply rule, as the tasks module does.
func mailKindsModule() Manifest {
	return Manifest{
		Name: "kinds", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh",
		Permissions: []string{modproto.PermMailSend, modproto.PermMailClose, modproto.PermMailRead},
		Mail: MailCaps{Senders: []string{"system:kinds"}, Kinds: []modproto.MailKind{{
			Kind: "task.question",
			Reply: &modproto.MailReplyRule{Refuse: &modproto.MailRefusal{
				Code:    "answer_on_task",
				Message: `letter {letter.id} is a task question; answer it on the task: ttasks comment {data.task_key} "<answer>"`,
			}},
			PromptHint: `answer: ttasks comment {data.task_key} "<answer>"`,
		}, {Kind: "task.budget_exhausted"}}},
	}
}

func TestValidateV2MailKindsAndSchemes(t *testing.T) {
	t.Parallel()
	refusal := func(m *Manifest) *modproto.MailRefusal { return m.Mail.Kinds[0].Reply.Refuse }
	withSchemes := func(m *Manifest, schemes ...string) {
		m.Permissions = append(m.Permissions, modproto.PermMailAddresses)
		m.Mail.AddressSchemes = schemes
	}
	withoutKinds := func(perm string) func(*Manifest) {
		return func(m *Manifest) { m.Mail.Kinds = nil; m.Permissions = []string{modproto.PermMailSend, perm} }
	}
	long := strings.Repeat("x", 501)
	cases := []struct {
		name    string
		mutate  func(*Manifest)
		wantErr string // "" means valid
	}{
		{"task.question with refusal", func(*Manifest) {}, ""},
		{"kind without dot", func(m *Manifest) { m.Mail.Kinds[1].Kind = "message" }, `"message"`},
		{"kind uppercase", func(m *Manifest) { m.Mail.Kinds[1].Kind = "Task.q" }, `"Task.q"`},
		{"kind empty", func(m *Manifest) { m.Mail.Kinds[1].Kind = "" }, `""`},
		{"kind twice", func(m *Manifest) { m.Mail.Kinds[1].Kind = "task.question" }, `"task.question"`},
		{"kind of the core", func(m *Manifest) { m.Mail.Kinds[1].Kind = "budget.warn" }, `"budget.warn"`},
		{"refusal code bad", func(m *Manifest) { refusal(m).Code = "Answer-On" }, "Answer-On"},
		{"refusal message empty", func(m *Manifest) { refusal(m).Message = "" }, "task.question"},
		{"refusal message long", func(m *Manifest) { refusal(m).Message = long }, "task.question"},
		{"hint long", func(m *Manifest) { m.Mail.Kinds[0].PromptHint = long }, "task.question"},
		{"hint line break", func(m *Manifest) { m.Mail.Kinds[0].PromptHint = "a\nb" }, "task.question"},
		{"placeholder unknown", func(m *Manifest) { refusal(m).Message = "letter {letter.subject}" }, "{letter.subject}"},
		{"placeholder bad data name", func(m *Manifest) { m.Mail.Kinds[0].PromptHint = "x {data.Task}" }, "{data.Task}"},
		{"placeholder empty data name", func(m *Manifest) { refusal(m).Message = "x {data.}" }, "{data.}"},
		{"reply without refuse", func(m *Manifest) { m.Mail.Kinds[0].Reply = &modproto.MailReplyRule{} }, "task.question"},
		{"schemes with permission", func(m *Manifest) { withSchemes(m, "queue2", "tickets") }, ""},
		{"schemes without permission", func(m *Manifest) { m.Mail.AddressSchemes = []string{"tickets"} }, modproto.PermMailAddresses},
		{"scheme uppercase", func(m *Manifest) { withSchemes(m, "Queue") }, `"Queue"`},
		{"scheme empty", func(m *Manifest) { withSchemes(m, "") }, `""`},
		{"scheme of the core", func(m *Manifest) { withSchemes(m, "agent") }, `"agent"`},
		{"scheme twice", func(m *Manifest) { withSchemes(m, "tickets", "tickets") }, `"tickets"`},
		{"close without kinds", withoutKinds(modproto.PermMailClose), modproto.PermMailClose},
		{"read without kinds", withoutKinds(modproto.PermMailRead), modproto.PermMailRead},
		{"prefix ending in dash", func(m *Manifest) { m.Mail.LegacyKeyPrefixes = []string{"tn-"} }, ""},
		{"prefix ending in neither", func(m *Manifest) { m.Mail.LegacyKeyPrefixes = []string{"tn"} }, `"tn"`},
	}
	for _, tc := range cases {
		m := mailKindsModule()
		tc.mutate(&m)
		err := m.Validate()
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: rejected: %v", tc.name, err)
		case tc.wantErr != "" && err == nil:
			t.Errorf("%s: accepted, want an error naming %s", tc.name, tc.wantErr)
		case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
			t.Errorf("%s: error %q does not name %s", tc.name, err, tc.wantErr)
		}
	}
	// A protocol 1 manifest refuses both fields.
	for name, mutate := range map[string]func(*Manifest){
		"kinds":   func(m *Manifest) { m.Mail.Kinds = []modproto.MailKind{{Kind: "task.question"}} },
		"schemes": func(m *Manifest) { m.Mail.AddressSchemes = []string{"tickets"} },
	} {
		m, _ := ParseManifest([]byte(goodManifest))
		if err := m.Validate(); err != nil {
			t.Fatalf("protocol 1 base manifest rejected: %v", err)
		}
		mutate(&m)
		err := m.Validate()
		if err == nil || !strings.Contains(err.Error(), "declares protocol_version 1 but has protocol 2 sections") {
			t.Errorf("protocol 1 with %s: error = %v, want the protocol 2 sections refusal", name, err)
		}
	}
}

// The mail kinds and address schemes of a modproto manifest survive
// ManifestOf, and the module's token identity carries them.
func TestManifestOfKeepsMailKindsAndSchemes(t *testing.T) {
	t.Parallel()
	src := mailKindsModule()
	wire := modproto.Manifest{Name: src.Name, Version: src.Version, ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh",
		Permissions: append(src.Permissions, modproto.PermMailAddresses),
		Mail:        modproto.MailV2{Senders: src.Mail.Senders, Kinds: src.Mail.Kinds, AddressSchemes: []string{"tickets"}}}
	m, err := ManifestOf(wire)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("rejected: %v", err)
	}
	if !reflect.DeepEqual(m.Mail.Kinds, wire.Mail.Kinds) || !reflect.DeepEqual(m.Mail.AddressSchemes, wire.Mail.AddressSchemes) {
		t.Fatalf("mail = %+v, want kinds %+v and schemes %v", m.Mail, wire.Mail.Kinds, wire.Mail.AddressSchemes)
	}
	id := moduleIdentity(m, false)
	if !reflect.DeepEqual(id.Kinds, []string{"task.question", "task.budget_exhausted"}) || !reflect.DeepEqual(id.AddressSchemes, []string{"tickets"}) {
		t.Fatalf("identity kinds %v schemes %v", id.Kinds, id.AddressSchemes)
	}
}

// A bundled manifest may declare the hooks iteration.prepare and mail.tidy.
func TestManifestBundledDeclaresIterationHooks(t *testing.T) {
	t.Parallel()
	m := Manifest{Name: "tasks", Version: "1.0.0", ProtocolVersion: modproto.ProtocolV2, Exec: "run.sh",
		Hooks: []string{modproto.HookIterationPrepare, modproto.HookMailTidy}}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest with the iteration hooks rejected: %v", err)
	}
	if err := CheckPermissions(m, true); err != nil {
		t.Fatalf("bundled manifest with the iteration hooks refused: %v", err)
	}
}

func TestManifestExternalAgentFieldsRefused(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	for _, tc := range []struct{ name, manifest, want string }{
		{
			name: "permission",
			manifest: `{"name":"ext","version":"1.0.0","protocol_version":2,"exec":"run.sh",` +
				`"permissions":["agents.fields"]}`,
			want: "permission " + modproto.PermAgentsFields,
		},
		{
			name: "field declaration",
			manifest: `{"name":"ext","version":"1.0.0","protocol_version":2,"exec":"run.sh",` +
				`"agent_fields":["current_goal_task_key"]}`,
			want: "agent_fields",
		},
	} {
		src := writeModuleSource(t, tc.manifest)
		_, err := h.Install(src)
		ue := wantUserError(t, err, "permission_denied", http.StatusForbidden)
		if !strings.Contains(ue.Msg, tc.want) {
			t.Errorf("%s: message %q does not name %s", tc.name, ue.Msg, tc.want)
		}
	}
}

// An external module that declares iteration.prepare or mail.tidy is refused
// at install with 403 permission_denied naming the hook: only a module
// shipped with tariboy may decide what an iteration works on.
func TestManifestExternalIterationHooksRefused(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	for _, hook := range []string{modproto.HookIterationPrepare, modproto.HookMailTidy} {
		src := writeModuleSource(t, fmt.Sprintf(`{"name":"ext","version":"1.0.0","protocol_version":2,"exec":"run.sh","hooks":[%q]}`, hook))
		_, err := h.Install(src)
		ue := wantUserError(t, err, "permission_denied", http.StatusForbidden)
		if !strings.Contains(ue.Msg, "hook "+hook) {
			t.Errorf("%s: message %q does not name the hook", hook, ue.Msg)
		}
	}
	if mods := h.Modules(); len(mods) != 0 {
		t.Fatalf("Modules after the refused installs = %+v", mods)
	}
}

func TestMaintenanceNightlyProviders(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, func(c *HostConfig) { c.ModulesOff = true })
	for _, name := range []string{"first", "second"} {
		manifest := fmt.Sprintf(`{"name":%q,"version":"1.0.0","protocol_version":2,"exec":"run.sh","hooks":["maintenance.nightly"]}`, name)
		if _, err := h.Install(writeModuleSource(t, manifest)); err != nil {
			t.Fatalf("install %s maintenance provider: %v", name, err)
		}
	}
}

func TestEventDeclarations(t *testing.T) {
	for _, typ := range []string{"module.other.ready", "module.onex.ready", "module.one..ready", "module.one.*,x", "agent.removed", "module.one.ready"} {
		raw := `{"name":"one","version":"1","exec":"run","protocol_version":2,"permissions":["events.publish:` + typ + `"],"publishes":[{"type":"` + typ + `","version":1,"schema":{"type":"object"}}]}`
		if _, err := validatedManifest([]byte(raw)); (err == nil) != (typ == "module.one.ready") {
			t.Errorf("%s: %v", typ, err)
		}
		for _, bad := range []string{strings.Replace(raw, `"version":1`, `"version":0`, 1), strings.Replace(raw, `"object"`, `"string"`, 1), strings.Replace(raw, `"object"`, `"object","$ref":"https://example.invalid/s"`, 1)} {
			if _, err := validatedManifest([]byte(bad)); err == nil {
				t.Error(bad)
			}
		}
	}
}

func TestPublicEventSchemaNumbers(t *testing.T) {
	const raw = `{"name":"one","version":"1","exec":"run","protocol_version":2,"permissions":["events.publish:module.one.ready"],"publishes":[{"type":"module.one.ready","version":1,"schema":{"type":"object","properties":{"n":{"const":9007199254740993}}}}]}`
	m, err := validatedManifest([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	pubs, err := m.CompilePublications()
	if err != nil {
		t.Fatal(err)
	}
	if err := pubs["module.one.ready"].Schema.Validate(map[string]any{"n": json.Number("9007199254740993")}); err != nil {
		t.Error(err)
	}
	if _, err := validatedManifest([]byte(strings.Replace(raw, `"type":"object"`, `"type":"string","type":"object"`, 1))); err == nil {
		t.Fatal("duplicate schema key accepted")
	}
}
