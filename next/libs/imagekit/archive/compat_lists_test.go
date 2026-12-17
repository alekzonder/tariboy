package archive

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func compatList(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(compatDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// The daemon checks the same fixtures in internal/image.
func TestFormatListsMatchCompatFiles(t *testing.T) {
	got := slices.Sorted(slices.Values(skillCategories))
	if want := compatList(t, "skill-categories.txt"); !slices.Equal(got, want) {
		t.Fatalf("skillCategories = %v, skill-categories.txt = %v", got, want)
	}
	if want := compatList(t, "capability-name.txt"); len(want) != 1 || capabilityNamePattern.String() != want[0] {
		t.Fatalf("capabilityNamePattern = %s, capability-name.txt = %v", capabilityNamePattern, want)
	}
}

func TestToolCapabilities(t *testing.T) {
	for name, valid := range map[string]bool{"sample.measure": true, "sample": true, ".tool": false, "sample.": false, "a.b.c": false, "a..b": false, "a.1": false} {
		if capabilityNamePattern.MatchString(name) != valid {
			t.Errorf("capability %q: want valid=%t", name, valid)
		}
	}
}
