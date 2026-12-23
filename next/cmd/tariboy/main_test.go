package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/version"
)

func TestOfflineCommand(t *testing.T) {
	if arg := os.Getenv("TARIBOY_TEST_ARG"); arg != "" {
		os.Args = []string{"tariboy", arg}
		main()
		os.Exit(0)
	}
	t.Setenv("TARIBOY_CONFIG", t.TempDir()+"/missing")
	for _, tc := range []struct {
		arg, stdout, stderr string
		code                int
	}{
		{"--version", version.Version + "\n", "", 0},
		{"--context", "", "context", 2},
	} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOfflineCommand$")
		cmd.Env = append(os.Environ(), "TARIBOY_TEST_ARG="+tc.arg)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if cmd.ProcessState.ExitCode() != tc.code || string(out) != tc.stdout || (tc.stderr == "" && stderr.Len() != 0) || !strings.Contains(stderr.String(), tc.stderr) {
			t.Errorf("%s: stdout %q stderr %q err %v", tc.arg, out, stderr.String(), err)
		}
	}
}
