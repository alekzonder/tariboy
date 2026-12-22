package archive

import "testing"

func TestToolCapabilities(t *testing.T) {
	for name, valid := range map[string]bool{"sample.measure": true, "sample": true, ".tool": false, "sample.": false, "a.b.c": false, "a..b": false, "a.1": false} {
		if capabilityNamePattern.MatchString(name) != valid {
			t.Errorf("capability %q: want valid=%t", name, valid)
		}
	}
}
