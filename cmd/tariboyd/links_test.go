package main

import (
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// linkedModuleExceptions are the module packages the daemon may link.
//
// Remove all three when embedded Tasks, its service and workflow image store
// move to a separate process.
var linkedModuleExceptions = []string{
	"github.com/alekzonder/tariboy/internal/modules/tasks",
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks",
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage",
}

// linkedModules returns the packages of deps below internal/modules that the
// daemon may not link.
func linkedModules(deps []string) []string {
	var bad []string
	for _, pkg := range deps {
		if !strings.Contains(pkg, "/internal/modules/") && !strings.HasSuffix(pkg, "/internal/modules") {
			continue
		}
		if !slices.Contains(linkedModuleExceptions, pkg) {
			bad = append(bad, pkg)
		}
	}
	return bad
}

// TestDaemonDoesNotLinkModules keeps the daemon core-only: no package below
// internal/modules may be among the dependencies of the daemon executable,
// except linkedModuleExceptions. A module reaches the daemon as a separate
// process, never as linked code.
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
	for _, pkg := range linkedModules(deps) {
		t.Errorf("cmd/tariboyd links the module package %s", pkg)
	}
}

// TestLinkedModulesAllowsOnlyTheExceptions checks the exact embedded package set.
func TestLinkedModulesAllowsOnlyTheExceptions(t *testing.T) {
	t.Parallel()
	const repo = "github.com/alekzonder/tariboy/"
	deps := []string{
		repo + "internal/modules/tasks",
		repo + "internal/modules/tasks/tasks",
		repo + "internal/modules/tasks/workflowimage",
		repo + "internal/modules/tasks/sub",
		repo + "internal/modules/tasks/taskcli",
		repo + "internal/modules/tasks/tasks/sub",
		repo + "internal/modules/tasksx",
		repo + "internal/modules/scripts",
		repo + "internal/modules",
		repo + "internal/modkit",
	}
	want := []string{
		repo + "internal/modules/tasks/sub",
		repo + "internal/modules/tasks/taskcli",
		repo + "internal/modules/tasks/tasks/sub",
		repo + "internal/modules/tasksx",
		repo + "internal/modules/scripts",
		repo + "internal/modules",
	}
	if got := linkedModules(deps); !reflect.DeepEqual(got, want) {
		t.Fatalf("linkedModules = %q, want %q", got, want)
	}
}
