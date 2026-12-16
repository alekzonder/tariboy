package main

import (
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// linkedModules returns the packages of deps below internal/modules that the
// daemon may not link.
func linkedModules(deps []string) []string {
	const modules = "github.com/alekzonder/tariboy/internal/modules"
	var bad []string
	for _, pkg := range deps {
		if pkg != modules && !strings.HasPrefix(pkg, modules+"/") {
			continue
		}
		bad = append(bad, pkg)
	}
	return bad
}

// TestDaemonDoesNotLinkModules checks the production dependency graph of
// the daemon and all core packages, including those outside the executable.
func TestDaemonDoesNotLinkModules(t *testing.T) {
	t.Parallel()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go tool is not in PATH; cannot list the daemon dependencies")
	}
	out, err := exec.Command(goTool, "list", "-deps", ".", "github.com/alekzonder/tariboy/internal/core/...").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	deps := strings.Fields(string(out))
	own := "github.com/alekzonder/tariboy/cmd/tariboyd"
	if len(deps) == 0 || !slices.Contains(deps, own) {
		t.Fatalf("go list -deps lists %d packages and not %s: the check would pass on nothing", len(deps), own)
	}
	if !slices.Contains(deps, "github.com/alekzonder/tariboy/internal/core/daemon") {
		t.Error("go list -deps missed internal/core/daemon")
	}
	for _, dep := range deps {
		if !allowedCoreDependency(dep) {
			t.Errorf("daemon or core links unexpected repository package %s", dep)
		}
	}
	for _, client := range []string{"regclient", "compose"} {
		if slices.Contains(deps, "github.com/alekzonder/tariboy/internal/"+client) {
			t.Errorf("cmd/tariboyd links internal/%s, which belongs in the operator CLI", client)
		}
	}
	for _, pkg := range linkedModules(deps) {
		t.Errorf("cmd/tariboyd links the module package %s", pkg)
	}
	for _, pkg := range []string{"composefile", "teamportable"} {
		if slices.Contains(deps, "github.com/alekzonder/tariboy/internal/"+pkg) {
			t.Errorf("cmd/tariboyd links internal/%s, which belongs in Compose", pkg)
		}
	}
}

func TestLinkedModulesRejectsAllModulePackages(t *testing.T) {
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
		repo + "sdk/modkit",
		"example.org/internal/modules/tasks",
	}
	want := []string{
		repo + "internal/modules/tasks",
		repo + "internal/modules/tasks/tasks",
		repo + "internal/modules/tasks/workflowimage",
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

func allowedCoreDependency(pkg string) bool {
	const repo = "github.com/alekzonder/tariboy"
	if pkg == repo {
		return false
	}
	path, local := strings.CutPrefix(pkg, repo+"/")
	if !local || path == "cmd/tariboyd" || path == "internal/core" || strings.HasPrefix(path, "internal/core/") {
		return true
	}
	switch path {
	// Shared image engine only. The standalone CLI and harness stay out of core.
	case "libs/imagekit", "libs/imagekit/archive", "libs/imagekit/fetch", "libs/imagekit/flock",
		"libs/imagekit/fsafe", "libs/imagekit/gitx", "libs/imagekit/imgstore", "libs/imagekit/lock",
		"libs/imagekit/paths", "libs/imagekit/skill", "libs/imagekit/skillslock", "libs/imagekit/source",
		"libs/imagekit/stores", "libs/imagekit/tfile":
		return true
	case "internal/modulemanifest", "internal/paths", "internal/logrotate", "internal/apierror", "internal/mailproto", "internal/operatorproto",
		"internal/bundled", "sdk/apischema", "internal/image", "internal/imagecontract", "internal/imagefile", "internal/imageref",
		"sdk/migrate", "sdk/protocol", "internal/portablearchive", "internal/recurrence",
		"internal/refstore", "internal/rolefile", "internal/safefs", "internal/scriptproto",
		"internal/groupproto", "internal/schedulerproto", "internal/storeproto", "internal/taskproto", "internal/telegramproto", "internal/tidy",
		"internal/version", "internal/workflowproto/workflowfile":
		return true
	}
	return false
}

func TestAllowedCoreDependency(t *testing.T) {
	t.Parallel()
	const repo = "github.com/alekzonder/tariboy"
	for _, path := range []string{"", "/internal/corex", "/internal/bundled/sub", "/internal/version/sub", "/sdk/protocol2",
		"/internal/workflowproto/workflowarchive", "/cmd/tariboyd/sub", "/tbox/imagekit", "/tbox/internal/archive", "/tbox/internal/cli", "/tbox/internal/harness", "/libs/imagekit/other", "/other"} {
		if allowedCoreDependency(repo + path) {
			t.Errorf("unexpectedly allowed %s", repo+path)
		}
	}
	for _, path := range []string{"/internal/core", "/internal/core/sub", "/internal/bundled", "/internal/version", "-other/internal/client"} {
		if !allowedCoreDependency(repo + path) {
			t.Errorf("unexpectedly rejected %s", repo+path)
		}
	}
}

// TestRegistryDependencies checks the full closure, including any indirect
// route back to daemon services through a shared package.
func TestRegistryDependencies(t *testing.T) {
	t.Parallel()
	const registry = core + "/registry"
	deps := strings.Fields(string(goList(t, "../..", "-deps", registry+"/...")))
	if !slices.Contains(deps, registry) {
		t.Fatal("go list missed the command registry")
	}
	for _, dep := range deps {
		if inTree(dep, project) && !inTree(dep, registry) && dep != project+"/sdk/apischema" {
			t.Errorf("registry depends on %s", dep)
		}
	}
}

func TestSharedClientDependencies(t *testing.T) {
	t.Parallel()
	packages := []string{project + "/internal/paths", project + "/internal/logrotate", project + "/internal/mailproto", project + "/internal/apierror"}
	deps := strings.Fields(string(goList(t, "../..", append([]string{"-deps"}, packages...)...)))
	for _, dep := range deps {
		if inTree(dep, project) && dep != project+"/internal/tidy" && !slices.Contains(packages, dep) {
			t.Errorf("shared client packages depend on %s", dep)
		}
	}
}

func TestImageClientDependencies(t *testing.T) {
	t.Parallel()
	deps := strings.Fields(string(goList(t, "../..", "-deps", "./internal/regclient", "./internal/image")))
	for _, dep := range deps {
		if inTree(dep, core) || inTree(dep, project+"/internal/modules") {
			t.Errorf("image client depends on %s", dep)
		}
	}
}

func TestManifestDependencies(t *testing.T) {
	t.Parallel()
	for _, dep := range strings.Fields(string(goList(t, "../..", "-deps", "./internal/modulemanifest"))) {
		if inTree(dep, core) && dep != core+"/registry" || inTree(dep, project+"/internal/modules") {
			t.Errorf("shared manifest depends on %s", dep)
		}
	}
}

func TestOperatorContractDependencies(t *testing.T) {
	t.Parallel()
	for _, dep := range strings.Fields(string(goList(t, "../..", "-deps", "./internal/operatorproto"))) {
		if inTree(dep, project) && dep != project+"/internal/operatorproto" && dep != project+"/internal/apierror" && dep != project+"/sdk/protocol" {
			t.Errorf("operator contracts depend on %s", dep)
		}
	}
}
