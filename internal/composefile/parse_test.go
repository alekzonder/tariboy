package compose

import "testing"

func TestUnknownFieldError(t *testing.T) {
	t.Parallel()
	_, err := Parse([]byte("version: 1\nagents:\n  worker: {extra: 1}\n"))
	const want = "parse compose file: yaml: unmarshal errors:\n  line 3: field extra not found in type compose.AgentSpec"
	if err == nil || err.Error() != want {
		t.Fatalf("Parse error = %v, want %q", err, want)
	}
}
