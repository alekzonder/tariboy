package commands

import (
	"bytes"
	"encoding/json"

	"github.com/alekzonder/tariboy/internal/core/harness"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
	"github.com/alekzonder/tariboy/internal/operatorproto"
	"github.com/invopop/jsonschema"
)

// Response types of the module, harness and secret commands. Each command declares its type with registry.WithResult, which
// derives the OpenAPI result schema from it.

// ModuleInstallResult reports the version activated by module.install.
type ModuleInstallResult struct {
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	Types     []string `json:"types" jsonschema_extras:"nullable=true"`
	Installed bool     `json:"installed"`
}

// ModuleSummary is one installed module in the module.ls list. Health is the
// module's last health report, a JSON object.
type ModuleSummary struct {
	Name    string          `json:"name"`
	Version string          `json:"version"`
	Types   []string        `json:"types" jsonschema_extras:"nullable=true"`
	Enabled bool            `json:"enabled"`
	State   string          `json:"state"`
	Health  json.RawMessage `json:"health"`
}

// ModuleList is the module.ls result.
type ModuleList struct {
	Modules []ModuleSummary `json:"modules"`
	Count   int             `json:"count"`
}

// ModuleContribution is the operator commands and settings of one enabled
// module. It encodes like modulehost.Contribution under a module-prefixed
// component name.
type ModuleContribution modulehost.Contribution

// ModuleContributionList is the module.contributions result: the operator
// commands and settings of every enabled module that declares any.
type ModuleContributionList struct {
	CommandSets []modulemanifest.CommandSet `json:"command_sets,omitempty"`

	Modules []ModuleContribution `json:"modules"`
	Count   int                  `json:"count"`
}

func moduleContributionList(items []modulehost.Contribution) ModuleContributionList {
	out := ModuleContributionList{Count: len(items)}
	if items != nil {
		out.Modules = make([]ModuleContribution, len(items))
		for i, item := range items {
			out.Modules[i] = ModuleContribution(item)
		}
	}
	return out
}

// ModuleMail is a module's declared mail surface: whether it sends letters
// and whether it receives the letters of its inbox.
type ModuleMail struct {
	Send    bool `json:"send"`
	Receive bool `json:"receive"`
}

// ModuleView is one module's stored record, live state and socket
// (module.inspect, module.enable, module.disable).
type ModuleView struct {
	Name            string     `json:"name"`
	Version         string     `json:"version"`
	Types           []string   `json:"types" jsonschema_extras:"nullable=true"`
	ProtocolVersion int        `json:"protocol_version"`
	Exec            string     `json:"exec"`
	SourcePath      string     `json:"source_path"`
	Mail            ModuleMail `json:"mail"`
	Enabled         bool       `json:"enabled"`
	State           string     `json:"state"`
	InstalledAt     string     `json:"installed_at"`
	Socket          string     `json:"socket"`
	// Permissions and Capabilities are the module API permissions and agent
	// capabilities a protocol 2 module declares in its manifest.
	Permissions  []string `json:"permissions,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	// Bundled marks a module shipped with tariboy.
	Bundled bool `json:"bundled,omitempty"`
}

// ModuleRemoved names the module removed by module.rm.
type ModuleRemoved struct {
	Removed string `json:"removed"`
}

// ModuleRestarted names the module restarted by module.restart.
type ModuleRestarted struct {
	Restarted string `json:"restarted"`
}

// ModuleLogs is the tail of a module's captured output. Lines is null when
// the log file exists but is empty.
type ModuleLogs struct {
	Lines []string `json:"lines" jsonschema_extras:"nullable=true"`
	Count int      `json:"count"`
}

// moduleResult converts a module host map into its response type. The host
// interface returns maps; decoding rejects a key the type lacks, so the typed
// response can never drop one silently.
func moduleResult[T any](value any) (T, error) {
	var out T
	data, err := json.Marshal(value)
	if err != nil {
		return out, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return out, decoder.Decode(&out)
}

// HarnessModel is one model a harness offers, with the efforts it accepts
// when they differ from the harness-wide list.
type HarnessModel struct {
	ID      string   `json:"id"`
	Label   string   `json:"label,omitempty"`
	Efforts []string `json:"efforts,omitempty"`
}

// HarnessModelCatalog is the model and effort list of one harness on the
// daemon's host (harness.models). Error explains an empty list.
type HarnessModelCatalog struct {
	Harness string         `json:"harness"`
	Models  []HarnessModel `json:"models" jsonschema_extras:"nullable=true"`
	Efforts []string       `json:"efforts" jsonschema_extras:"nullable=true"`
	Error   string         `json:"error"`
}

func harnessModelCatalog(catalog harness.Catalog) HarnessModelCatalog {
	out := HarnessModelCatalog{Harness: catalog.Harness, Efforts: catalog.Efforts, Error: catalog.Error}
	if catalog.Models != nil {
		out.Models = make([]HarnessModel, len(catalog.Models))
		for i, model := range catalog.Models {
			out.Models[i] = HarnessModel(model)
		}
	}
	return out
}

// CodexApprovalMode is how the daemon starts codex.
type CodexApprovalMode string

// JSONSchemaExtend lists the codex approval modes.
func (CodexApprovalMode) JSONSchemaExtend(s *jsonschema.Schema) {
	s.Enum = make([]any, len(harness.CodexApprovalModes))
	for i, mode := range harness.CodexApprovalModes {
		s.Enum[i] = mode
	}
}

// HarnessCodexApproval is the codex approval mode of this daemon.
type HarnessCodexApproval struct {
	Mode CodexApprovalMode `json:"mode"`
}

type SecretStored = operatorproto.SecretStored

// SecretKeyList lists an agent's secret keys; values are never returned.
type SecretKeyList struct {
	Keys  []string `json:"keys"`
	Count int      `json:"count"`
}

// SecretRemoved names the secret key secret.rm removed.
type SecretRemoved struct {
	Removed string `json:"removed"`
}

// ModuleRoutes is the module.routes result: the body the running module
// answers on GET /routes, encoded unchanged. The host guarantees only a JSON
// object, or null when the module sends an empty or unparsable body.
type ModuleRoutes struct {
	Body map[string]any `json:"-"`
}

// MarshalJSON encodes the module body as is.
func (r ModuleRoutes) MarshalJSON() ([]byte, error) { return json.Marshal(r.Body) }

// JSONSchema describes the module-defined routes body as an open object.
func (ModuleRoutes) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type:        "object",
		Description: "Module-defined external channel routes; the module defines the shape.",
		Extras:      map[string]any{"nullable": true},
	}
}

// ModuleActionResult is the module.action result: the result value of the
// action response when the module sends one, otherwise the response without
// its subscriptions. The module defines the value, which may be any JSON value.
type ModuleActionResult struct {
	Value any `json:"-"`
}

// MarshalJSON encodes the module value as is.
func (r ModuleActionResult) MarshalJSON() ([]byte, error) { return json.Marshal(r.Value) }

// JSONSchema accepts any JSON value.
func (ModuleActionResult) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Description: "Module-defined action result; the module defines the shape, which may be any JSON value."}
}

// moduleActionResult returns the result value of the response when present,
// otherwise a copy of the response (an object, never null) without the
// subscriptions the host applied.
func moduleActionResult(response map[string]any) ModuleActionResult {
	if result, ok := response["result"]; ok {
		return ModuleActionResult{Value: result}
	}
	public := ModuleActionResult{Value: map[string]any{}}
	for key, value := range response {
		if key != "subscriptions" {
			public.Value.(map[string]any)[key] = value
		}
	}
	return public
}
