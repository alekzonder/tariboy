package modproto

import (
	"errors"
	"math"
	"regexp"
	"strconv"
)

const (
	MaxAgentReferences     = 500
	MaxAgentReferenceBytes = 2 << 20
)

// Conflict codes distinguish a stale module set from a changed or removing agent.
const (
	CodeReferenceConflict = "reference_conflict"
	CodeAgentChanged      = "agent_changed"
	CodeAgentRemoving     = "agent_removing"
)

var (
	ErrInvalidAgentReference  = errors.New("invalid agent reference request")
	ErrAgentReferenceTooLarge = errors.New("agent reference exceeds byte limit")
)

var agentNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidAgentName is the agent-name grammar shared by the host and modules.
// Names cannot contain separators, traversal components or JSON escapes.
func ValidAgentName(name string) bool { return agentNameRE.MatchString(name) }

// ValidAgentReferenceVersion accepts the initial version and 128-bit tokens.
func ValidAgentReferenceVersion(version string) bool {
	return version == "0" || ValidAgentIncarnation(version)
}

type AgentReference struct {
	Name        string `json:"name"`
	Incarnation string `json:"incarnation"`
}

type AgentReferencePage struct {
	Version    string           `json:"version"`
	References []AgentReference `json:"references"`
	Total      int64            `json:"total"`
}

type AgentReferencePatch struct {
	Version string           `json:"version"`
	Hold    []AgentReference `json:"hold"`
	Release []AgentReference `json:"release"`
}

type AgentReferenceResult struct {
	Version string `json:"version"`
}

// JSONSize is exact for valid references because neither string needs escaping.
func (r AgentReference) JSONSize() int {
	return len(`{"name":"","incarnation":""}`) + len(r.Name) + len(r.Incarnation)
}

// AgentReferencePageBudget is the space for pairs and their commas, including
// the encoder's final newline in the cost of the empty success envelope.
func AgentReferencePageBudget(version string, total int64) int {
	const overhead = len(`{"ok":true,"result":{"version":"","references":[],"total":}}`) + 1
	return MaxAgentReferenceBytes - overhead - len(version) - len(strconv.FormatInt(total, 10))
}

// AgentReferencePatchBudget is the space for pairs and their commas with
// both arrays present in a compact request.
func AgentReferencePatchBudget(version string) int {
	return MaxAgentReferenceBytes - len(`{"version":"","hold":[],"release":[]}`) - len(version)
}

// Validate requires that even a first hold can later be read and released
// individually with a full-width version and the largest possible total.
func (r AgentReference) Validate() error {
	if !ValidAgentIncarnation(r.Incarnation) || !ValidAgentName(r.Name) {
		return ErrInvalidAgentReference
	}
	// The incarnation and a noninitial version have the same encoded width.
	if r.JSONSize() > min(AgentReferencePageBudget(r.Incarnation, math.MaxInt64), AgentReferencePatchBudget(r.Incarnation)) {
		return ErrAgentReferenceTooLarge
	}
	return nil
}

func (p AgentReferencePatch) Validate() error {
	if !ValidAgentReferenceVersion(p.Version) || p.Hold == nil || p.Release == nil || len(p.Hold) > 0 && len(p.Release) > 0 {
		return ErrInvalidAgentReference
	}
	pairs := p.Hold
	if len(pairs) == 0 {
		pairs = p.Release
	}
	if len(pairs) > MaxAgentReferences {
		return ErrInvalidAgentReference
	}
	seen := make(map[string]bool, len(pairs))
	budget := AgentReferencePatchBudget(p.Version)
	for i, pair := range pairs {
		if err := pair.Validate(); err != nil {
			return err
		}
		if seen[pair.Name] {
			return ErrInvalidAgentReference
		}
		seen[pair.Name] = true
		if i > 0 {
			budget-- // comma
		}
		budget -= pair.JSONSize()
		if budget < 0 {
			return ErrAgentReferenceTooLarge
		}
	}
	return nil
}
