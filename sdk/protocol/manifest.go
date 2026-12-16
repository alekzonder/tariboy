package protocol

import (
	"encoding/json"
	"regexp"
)

var (
	moduleName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	dottedName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
)

// ValidModuleName checks the module name shared by manifests and module API paths.
func ValidModuleName(name string) bool { return moduleName.MatchString(name) }

// ValidDottedName checks a service name or mail kind, both of which require
// at least two dot-separated lowercase words.
func ValidDottedName(name string) bool { return dottedName.MatchString(name) }

// Manifest describes a protocol 2 module.
type Manifest struct {
	// Name is the module name.
	Name string `json:"name"`
	// Version is the module version.
	Version string `json:"version"`
	// ProtocolVersion is ProtocolV2.
	ProtocolVersion int `json:"protocol_version"`
	// Exec is the executable file of the module.
	Exec string `json:"exec"`
	// Description is a short human description.
	Description string `json:"description,omitempty"`
	// Requires lists the core and module versions the module needs.
	Requires Requires `json:"requires"`
	// Permissions are the module API permissions the module asks for.
	Permissions []string `json:"permissions"`
	// AgentFields are the core agent fields whose projections the module owns.
	AgentFields []string `json:"agent_fields,omitempty"`
	// Capabilities are the agent capabilities the module provides.
	Capabilities []string `json:"capabilities"`
	// Mail declares the letter senders of the module.
	Mail MailV2 `json:"mail"`
	// API declares the operator and agent surface the daemon proxies.
	API API `json:"api"`
	// AgentBins are the client programs the module ships for agents.
	AgentBins []AgentBin `json:"agent_bins,omitempty"`
	// Hooks are the hooks the module serves.
	Hooks []string `json:"hooks"`
	// Events are the event types the module reads.
	Events    []string           `json:"events"`
	Publishes []EventDeclaration `json:"publishes,omitempty"`
	// AgentData describes the per-agent data the module keeps.
	AgentData []AgentData `json:"agent_data,omitempty"`
	// LegacyTables are the daemon tables the module takes over once.
	LegacyTables []string `json:"legacy_tables,omitempty"`
	// UI encodes a versioned UI declaration.
	UI json.RawMessage `json:"ui,omitempty"`
}

// Requires lists version constraints.
type Requires struct {
	// Core is the constraint on the daemon version, for example ">=0.117.0".
	Core string `json:"core"`
	// Modules maps a required module to "", "*", "X.Y.Z" or ">=X.Y.Z".
	Modules map[string]string `json:"modules"`
}

// MailV2 declares the letter senders a module may use.
type MailV2 struct {
	// Senders are the system:<component> names the module may send as.
	Senders []string `json:"senders"`
	// LegacyKeyPrefixes are idempotency key prefixes of moved data that stay unprefixed.
	LegacyKeyPrefixes []string `json:"legacy_key_prefixes,omitempty"`
	// Kinds are the letter kinds the module owns, with their reply rules.
	Kinds []MailKind `json:"kinds,omitempty"`
	// AddressSchemes are the recipient schemes (<scheme>:<name>) the module
	// registers addresses of.
	AddressSchemes []string `json:"address_schemes,omitempty"`
}

// MailKind is one letter kind a module owns.
type MailKind struct {
	// Kind is the letter kind, for example "task.question".
	Kind string `json:"kind"`
	// Reply is what the core does with a reply to a letter of this kind.
	Reply *MailReplyRule `json:"reply,omitempty"`
	// PromptHint is a line the agent prompt shows under a letter of this
	// kind. It may carry {letter.id} and {data.<name>} placeholders.
	PromptHint string `json:"prompt_hint,omitempty"`
}

// MailReplyRule is the rule of a reply to a letter of a kind.
type MailReplyRule struct {
	// Refuse makes the core refuse the reply with this error.
	Refuse *MailRefusal `json:"refuse,omitempty"`
}

// MailRefusal is the error a refused reply answers with (status 409). Message
// may carry {letter.id} and {data.<name>} placeholders.
type MailRefusal struct {
	// Code is the error code.
	Code string `json:"code"`
	// Message is the error message.
	Message string `json:"message"`
}

// AgentBin is a client program the module ships for agents.
type AgentBin struct {
	// Name is the name of the link in the shared agent program directory.
	Name string `json:"name"`
	// Exec is the executable file in the module directory.
	Exec string `json:"exec"`
}

// AgentData describes one kind of per-agent data in a module.
type AgentData struct {
	// Name is the name shown in the deleted and kept lists of agent removal.
	Name string `json:"name"`
	// OnRemove is what happens to the data when the agent is removed, for example "delete".
	OnRemove string `json:"on_remove"`
	// Backup tells whether the data goes into backups.
	Backup bool `json:"backup"`
}
