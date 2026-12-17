package compose

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestComposeContractDependencies(t *testing.T) {
	t.Parallel()
	const internal = "github.com/alekzonder/tariboy/internal/"
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	// Inspect production imports only, without test fixtures.
	out, err := exec.CommandContext(ctx, "go", "list", "-deps", ".", "../teamportable").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	deps := strings.Fields(string(out))
	for _, name := range []string{"composefile", "teamportable"} {
		if !slices.Contains(deps, internal+name) {
			t.Fatalf("go list -deps missed internal/%s", name)
		}
	}
	for _, dep := range deps {
		if dep == "modernc.org/sqlite" {
			t.Errorf("Compose contracts depend on %s", dep)
		}
		path, ok := strings.CutPrefix(dep, internal)
		if !ok {
			continue
		}
		root, _, _ := strings.Cut(path, "/")
		switch root {
		case "core", "daemon", "daemonctl", "commands", "store", "stores", "client", "cli", "compose", "agent", "image", "schedule", "modules":
			t.Errorf("Compose contracts depend on %s", dep)
		}
	}
}
