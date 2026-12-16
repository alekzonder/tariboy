package compose

import (
	"encoding/json"
	"strings"
	"testing"
)

type modulesCaller struct{ names []string }

func (c modulesCaller) Call(method, route string, _ any) (json.RawMessage, error) {
	rows := []map[string]string{}
	for _, n := range c.names {
		rows = append(rows, map[string]string{"name": n})
	}
	return json.Marshal(map[string]any{"modules": rows, "count": len(rows)})
}

// validate --archive --daemon names each external capability an archived image
// needs that the daemon lacks; built-in capabilities need no install.
func TestCapabilityProblemsNameMissingExternalCapabilities(t *testing.T) {
	p := &packed{capabilities: map[string][]string{"dev:latest": {"tasks", "ghost", "present"}}}
	problems := capabilityProblems(modulesCaller{names: []string{"present"}}, p)
	if len(problems) != 1 || !strings.Contains(problems[0].Error(), "image dev:latest needs capability ghost") {
		t.Fatalf("problems = %v", problems)
	}
}
