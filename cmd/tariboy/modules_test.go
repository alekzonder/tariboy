package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/modules/scripts"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/version"
)

// installScriptsModule installs the bundled scripts module's manifest as the
// active version under the plugins directory of the isolated base, as the
// daemon does on its first start; the module executable itself is not needed
// to list its commands.
func installScriptsModule(t *testing.T) {
	t.Helper()
	p, err := paths.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(scripts.Manifest(version.Version))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.PluginsDir(), scripts.Name)
	if err := os.MkdirAll(filepath.Join(dir, version.Version), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, version.Version, "plugin.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "active-version"), []byte(version.Version+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The script commands come from the installed scripts module: help lists
// them while the daemon is down, and lists none without the module or with
// modules off.
func TestHelpListsInstalledModuleCommands(t *testing.T) {
	isolate(t)
	group := "\n  script "
	if out, _, _ := runCLI(t, "--help"); strings.Contains(out, group) {
		t.Fatalf("help without the module lists scripts:\n%s", out)
	}
	installScriptsModule(t)
	if out, errOut, _ := runCLI(t, "--help"); !strings.Contains(out, group+"          Manage agent background scripts") || errOut != "" {
		t.Fatalf("help with the module = %q %q", out, errOut)
	}
	out, errOut, code := runCLI(t, "script", "--help")
	if code != 0 || !strings.Contains(out, "run") || !strings.Contains(out, "schedule") || errOut != "" {
		t.Fatalf("script --help = %d %q %q", code, out, errOut)
	}
	t.Setenv("TARIBOY_MODULES", "off")
	if out, _, _ := runCLI(t, "--help"); strings.Contains(out, group) {
		t.Fatalf("help with modules off lists scripts:\n%s", out)
	}
}

// The tasks group comes from the tasks module, which the daemon serves in
// its own process: help lists it with no installed module and with modules
// off, and its commands stay CLI-hidden.
func TestHelpListsTheTasksModuleGroup(t *testing.T) {
	isolate(t)
	group := "\n  tasks            Manage native Tariboy tasks"
	for _, modules := range []string{"", "off"} {
		t.Setenv("TARIBOY_MODULES", modules)
		out, errOut, _ := runCLI(t, "--help")
		if !strings.Contains(out, group) || errOut != "" {
			t.Fatalf("help with modules %q = %q %q", modules, out, errOut)
		}
		if strings.Contains(out, "task-queues") {
			t.Fatalf("help with modules %q lists a CLI-hidden task command:\n%s", modules, out)
		}
	}
}

// Sequential because isolate changes the environment and Chdir changes the working directory.
func TestWorkflowVersionOffline(t *testing.T) {
	isolate(t)
	t.Chdir(t.TempDir())
	t.Setenv("TARIBOY_MODULES", "off")
	if err := os.WriteFile("Workflowfile.yaml", []byte("workflow_version: 1.2.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "Workflowfile.yaml")
	if err := os.WriteFile(path, []byte("workflow_version: 4.5.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"get"}, "1.2.3\n"},
		{[]string{"update", "minor", "--path", path}, "4.6.0\n"},
		{[]string{"get", "--path", path}, "4.6.0\n"},
		{[]string{"update", "patch"}, "1.2.4\n"},
	} {
		out, errOut, code := runCLI(t, append([]string{"workflow", "version"}, tc.args...)...)
		if code != 0 || errOut != "" || out != tc.want {
			t.Fatalf("workflow version %v = %d %q %q, want %q", tc.args, code, out, errOut, tc.want)
		}
	}
	for _, modules := range []string{"", "off"} {
		t.Setenv("TARIBOY_MODULES", modules)
		out, errOut, code := runCLI(t, "workflow", "--help")
		for _, verb := range []string{"validate", "build", "ls", "inspect", "rm", "version"} {
			if code != 0 || errOut != "" || !strings.Contains(out, "\n  "+verb+" ") {
				t.Fatalf("workflow help with modules %q = %d %q %q", modules, code, out, errOut)
			}
		}
	}
}
