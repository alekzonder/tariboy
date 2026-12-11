package modproto

import "time"

// AgentRemoveCheckTimeout is how long the core waits for one
// agent.remove.check answer.
const AgentRemoveCheckTimeout = 10 * time.Second

// AgentRemoveCheckRequest is the body of the agent.remove.check hook.
type AgentRemoveCheckRequest struct {
	// Agent is the agent whose removal is checked.
	Agent string `json:"agent"`
	// Mode is "remove" or "purge"; keep is not sent by the core.
	Mode string `json:"mode"`
}

// AgentRemoveCheckResponse is the answer of the agent.remove.check hook.
type AgentRemoveCheckResponse struct {
	// Allow permits the removal when true.
	Allow bool `json:"allow"`
	// Message explains a refusal when Allow is false.
	Message string `json:"message"`
}
