package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestModuleDoesNotLinkTheDaemon keeps the module executable independent of
// the daemon: it talks to the daemon over the module protocol only, so none of
// the daemon's packages may be among its dependencies.
func TestModuleDoesNotLinkTheDaemon(t *testing.T) {
	t.Parallel()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not in PATH; cannot list the module dependencies")
	}
	out, err := exec.Command(goTool, "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	deps := strings.Fields(string(out))
	own := "github.com/alekzonder/tariboy/cmd/tariboy-module-scripts"
	if len(deps) == 0 || !slices.Contains(deps, own) {
		t.Fatalf("go list -deps lists %d packages and not %s: the check would pass on nothing", len(deps), own)
	}
	forbidden := []string{"/internal/daemon", "/internal/loop", "/internal/commands", "/internal/store", "/internal/plugins"}
	for _, pkg := range deps {
		for _, suffix := range forbidden {
			if strings.HasSuffix(pkg, suffix) || strings.Contains(pkg, suffix+"/") {
				t.Errorf("cmd/tariboy-module-scripts links the daemon package %s", pkg)
			}
		}
	}

}
