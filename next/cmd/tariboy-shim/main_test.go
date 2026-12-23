package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestInvalidCommand(t *testing.T) {
	if os.Getenv("SHIM_TEST_COMMAND") == "1" {
		os.Args = []string{"tariboy-shim", "unknown"}
		main()
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInvalidCommand$")
	cmd.Env = append(os.Environ(), "SHIM_TEST_COMMAND=1")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "tariboy-shim: invalid shim command") {
		t.Fatalf("%q, %v", out, err)
	}
}
