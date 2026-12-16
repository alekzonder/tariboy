package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestModuleDoesNotLinkTheDaemon keeps all eight module executables independent of
// the daemon: they talk to the daemon over the module protocol only, so none of
// the daemon's packages may be among their dependencies.
func TestModuleDoesNotLinkTheDaemon(t *testing.T) {
	t.Parallel()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not in PATH; cannot list the module dependencies")
	}
	const cmd = "github.com/alekzonder/tariboy/cmd/"
	modules := []string{
		cmd + "tariboy-module-assessments",
		cmd + "tariboy-module-compose",
		cmd + "tariboy-module-groups",
		cmd + "tariboy-module-scheduler",
		cmd + "tariboy-module-scripts",
		cmd + "tariboy-module-stores",
		cmd + "tariboy-module-tasks",
		cmd + "tariboy-module-telegram",
	}
	args := append([]string{"list", "-deps"}, modules...)
	out, err := exec.Command(goTool, args...).Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	deps := strings.Fields(string(out))
	for _, module := range modules {
		if !slices.Contains(deps, module) {
			t.Fatalf("go list -deps missed %s", module)
		}
	}
	for _, pkg := range deps {
		if daemonPackage(pkg) {
			t.Errorf("a module links the daemon package %s", pkg)
		}
	}
}

func daemonPackage(pkg string) bool {
	path, local := strings.CutPrefix(pkg, "github.com/alekzonder/tariboy/internal/")
	if !local {
		return false
	}
	root, _, _ := strings.Cut(path, "/")
	switch root {
	case "commands", "core", "daemon", "loop", "modulehost", "store":
		return true
	}
	return false
}

func TestDaemonPackage(t *testing.T) {
	t.Parallel()
	const internal = "github.com/alekzonder/tariboy/internal/"
	for _, pkg := range []string{internal + "core", internal + "core/daemon", internal + "core/new/sub"} {
		if !daemonPackage(pkg) {
			t.Errorf("missed daemon package %s", pkg)
		}
	}
	for _, pkg := range []string{internal + "modules/telegram", internal + "corex", internal + "stores", "example.org/internal/core/daemon"} {
		if daemonPackage(pkg) {
			t.Errorf("misclassified %s as a daemon package", pkg)
		}
	}
}
