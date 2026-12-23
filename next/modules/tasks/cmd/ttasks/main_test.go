package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestIncompleteIteration(t *testing.T) {
	if os.Getenv("TTASKS_TEST_COMMAND") == "1" {
		os.Args = []string{"ttasks", "list"}
		main()
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestIncompleteIteration$")
	cmd.Env = append(os.Environ(), "TTASKS_TEST_COMMAND=1", "TARIBOY_TOOLS_TOKEN=", "TARIBOY_TOOLS_SOCKET=", "PATH=")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "ttasks: incomplete iteration environment") {
		t.Fatalf("ttasks list: %q, %v", out, err)
	}
}
