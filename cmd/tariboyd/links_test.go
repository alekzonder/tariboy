package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestDaemonDoesNotLinkModules keeps the daemon core-only: no package below
// internal/modules may be among the dependencies of the daemon executable. A
// module reaches the daemon as a separate process, never as linked code.
func TestDaemonDoesNotLinkModules(t *testing.T) {
	t.Parallel()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not in PATH; cannot list the daemon dependencies")
	}
	out, err := exec.Command(goTool, "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	deps := strings.Fields(string(out))
	own := "github.com/alekzonder/tariboy/cmd/tariboyd"
	if len(deps) == 0 || !slices.Contains(deps, own) {
		t.Fatalf("go list -deps lists %d packages and not %s: the check would pass on nothing", len(deps), own)
	}
	for _, pkg := range deps {
		if strings.Contains(pkg, "/internal/modules/") || strings.HasSuffix(pkg, "/internal/modules") {
			t.Errorf("cmd/tariboyd links the module package %s", pkg)
		}
	}
}
