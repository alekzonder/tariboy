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
