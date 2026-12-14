package plugins

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeScript writes a shell script with mode into dir.
func writeScript(t *testing.T, dir, name, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), mode); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverBundledListsModuleExecutables(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "leak") // not parallel: sets the environment
	dir := t.TempDir()
	good := `{"name":"scripts","version":"1.0.0","protocol_version":2,"exec":"tariboy-module-scripts","permissions":["agents.runtime"]}`
	writeScript(t, dir, "tariboy-module-scripts", `[ "$1" = manifest ] || exit 3
[ -z "$ANTHROPIC_API_KEY" ] || exit 4
echo '`+good+`'
`, 0o700)
	writeScript(t, dir, "tariboy-module-broken", "exit 1\n", 0o700)
	writeScript(t, dir, "tariboy-module-invalid", `echo '{"name":"Bad Name","version":"1.0.0","protocol_version":2,"exec":"x"}'`+"\n", 0o700)
	writeScript(t, dir, "tariboy-module-slow", "sleep 10\n", 0o700)
	writeScript(t, dir, "tariboy-module-plain", "echo '"+good+"'\n", 0o600)
	writeScript(t, dir, "tariboy-plugin-telegram", "echo '"+good+"'\n", 0o700)
	if err := os.Mkdir(filepath.Join(dir, "tariboy-module-dir"), 0o700); err != nil {
		t.Fatal(err)
	}

	found := DiscoverBundled(t.Context(), dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if len(found) != 1 {
		t.Fatalf("found = %+v, want only scripts", found)
	}
	if found[0].Executable != filepath.Join(dir, "tariboy-module-scripts") || found[0].Manifest.Name != "scripts" {
		t.Fatalf("found = %+v", found[0])
	}
}

func TestDiscoverBundledMissingDirectoryFindsNothing(t *testing.T) {
	t.Parallel()
	if found := DiscoverBundled(t.Context(), filepath.Join(t.TempDir(), "missing"), nil); len(found) != 0 {
		t.Fatalf("found = %+v", found)
	}
}

func TestValidateRejectsMalformedRequiresCore(t *testing.T) {
	t.Parallel()
	for _, core := range []string{"0.117.0", ">0.117.0", ">=0.117", ">=v0.117.0", ">=0.117.0-rc"} {
		m := Manifest{Name: "x", Version: "1.0.0", ProtocolVersion: 2, Exec: "run.sh"}
		m.Requires.Core = core
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "requires.core") {
			t.Errorf("requires.core %q: Validate = %v, want a requires.core error", core, err)
		}
	}
	m := Manifest{Name: "x", Version: "1.0.0", ProtocolVersion: 2, Exec: "run.sh"}
	m.Requires.Core = ">=0.117.0"
	if err := m.Validate(); err != nil {
		t.Fatalf("valid requires.core rejected: %v", err)
	}
}
