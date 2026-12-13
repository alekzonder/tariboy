package modproto

import "encoding/json"

// StopRequest is the body of the module.stop hook.
type StopRequest struct {
	// Reason is one of the StopReason* constants.
	Reason string `json:"reason"`
}

// ExportRequest is the body of the agent.export hook.
type ExportRequest struct {
	// Agent is the agent to export.
	Agent string `json:"agent"`
}

// ExportResponse is the answer of the agent.export hook.
type ExportResponse struct {
	// Data is the module's opaque data of the agent.
	Data json.RawMessage `json:"data"`
}

// ImportRequest is the body of the agent.import hook.
type ImportRequest struct {
	// Agent is the agent to import into.
	Agent string `json:"agent"`
	// OldName is the name the agent had when the data was exported.
	OldName string `json:"old_name,omitempty"`
	// AgentDir is the root of the agent directory.
	AgentDir string `json:"agent_dir,omitempty"`
	// Data is the data returned by agent.export.
	Data json.RawMessage `json:"data,omitempty"`
	// LegacyTables are rows of the daemon's legacy tables for this agent.
	LegacyTables map[string][]map[string]any `json:"legacy_tables,omitempty"`
	// Incarnation identifies the restored lifetime for the Goal provider.
	Incarnation string `json:"incarnation,omitempty"`
}

// SnapshotRequest is the body of the data.snapshot hook.
type SnapshotRequest struct {
	// Dir is the directory to write the snapshot into.
	Dir string `json:"dir"`
}
