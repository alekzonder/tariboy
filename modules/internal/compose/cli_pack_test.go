package compose

import (
	"encoding/json"
	"strings"
	"testing"
)

type modulesCaller struct{}

func (modulesCaller) Call(method, route string, _ any) (json.RawMessage, error) {
	return json.RawMessage(`{"modules":[{"name":"present","enabled":true},{"name":"disabled","enabled":false}]}`), nil
}

// validate --archive --daemon names each external capability an archived image
// needs that the daemon lacks or has disabled; built-in capabilities need no install.
func TestCapabilityProblemsNameMissingExternalCapabilities(t *testing.T) {
	p := &packed{capabilities: map[string][]string{"dev:latest": {"mail", "tasks", "ghost", "present", "disabled"}}}
	problems := capabilityProblems(modulesCaller{}, p)
	if len(problems) != 2 || !strings.Contains(problems[0].Error(), "image dev:latest needs capability ghost") ||
		!strings.Contains(problems[1].Error(), "image dev:latest needs capability disabled") {
		t.Fatalf("problems = %v", problems)
	}
}
