package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// runMainEnv makes the test binary run main with the arguments after the
// test flags, so the tests run the program as the daemon does.
const runMainEnv = "TARIBOY_TEST_RUN_MODULE_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(runMainEnv) == "1" {
		os.Args = append([]string{os.Args[0]}, os.Args[1:]...)
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runMain(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), runMainEnv+"=1")
	out, err := cmd.Output()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

// TestManifestArgumentPrintsAValidManifest feeds the output of
// "tariboy-module-scripts manifest" to the daemon's manifest parser.
func TestManifestArgumentPrintsAValidManifest(t *testing.T) {
	t.Parallel()
	out, code := runMain(t, "manifest")
	if code != 0 {
		t.Fatalf("manifest exit %d: %s", code, out)
	}
	m, err := plugins.ParseManifest([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest rejected: %v", err)
	}
	if m.Name != "scripts" || m.Version != version.Version || m.ProtocolVersion != modproto.ProtocolV2 ||
		m.Requires.Core != ">="+version.Version || len(m.API.Commands) != 9 || len(m.API.AgentRoutes) != 8 {
		t.Fatalf("manifest = %+v", m)
	}
}

func TestVersionArguments(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"--version", "version"} {
		out, code := runMain(t, arg)
		if code != 0 || strings.TrimSpace(out) != version.Version {
			t.Errorf("%s = %q exit %d", arg, out, code)
		}
	}
}

// TestScriptRunModeNeedsTheStateDescriptor: __script-run runs the script
// wrapper, which fails with exit 1 without the state file on fd 3, as
// tariboy-shim __script-run does.
func TestScriptRunModeNeedsTheStateDescriptor(t *testing.T) {
	t.Parallel()
	out, code := runMain(t, "__script-run", "--")
	if code != 1 {
		t.Fatalf("__script-run without a command = exit %d %q", code, out)
	}
}

// TestModuleWithoutEnvironmentFails: without the plugin environment the
// module refuses to serve.
func TestModuleWithoutEnvironmentFails(t *testing.T) {
	t.Parallel()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), runMainEnv+"=1", "TARIBOY_PLUGIN_SOCKET=", "TARIBOY_PLUGIN_WORKDIR=")
	if err := cmd.Run(); err == nil {
		t.Fatal("module ran without TARIBOY_PLUGIN_SOCKET")
	}
}
