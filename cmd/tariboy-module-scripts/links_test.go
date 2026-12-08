package main

import (
	"os/exec"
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
	for pkg := range strings.FieldsSeq(string(out)) {
		for _, daemonPkg := range []string{"daemon", "loop", "commands", "store", "plugins"} {
			if strings.HasSuffix(pkg, "/internal/"+daemonPkg) || strings.Contains(pkg, "/internal/"+daemonPkg+"/") {
				t.Errorf("cmd/tariboy-module-scripts links the daemon package %s", pkg)
			}
		}
	}
}
