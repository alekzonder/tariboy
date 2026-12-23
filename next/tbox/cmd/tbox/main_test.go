package main

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/tbox/internal/version"
)

func TestCommand(t *testing.T) {
	if flag.Arg(0) == "tbox" {
		os.Args = flag.Args()
		main()
	}
	t.Setenv("TBOX_IMAGE_DIR", "")
	t.Setenv("TBOX_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "prompts"), 0700); err != nil {
		t.Fatal(err)
	}
	const prompt = "hello\x1b[0m\n"
	if err := os.WriteFile(filepath.Join(dir, "prompts", "demo.md"), []byte(prompt), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args           []string
		stdout, stderr string
		code           int
	}{
		{[]string{"--version"}, version.Version + "\n", "", 0},
		{[]string{"unknown"}, "", "tbox: unknown command", 2},
		{[]string{"run"}, "", "tbox run: IMAGE and HARNESS are required", 2},
		{[]string{"store", "add", "local", dir}, "added local dir\n", "", 0},
		{[]string{"prompt", "local/demo"}, prompt, "", 0},
	} {
		args := append([]string{"-test.run=^TestCommand$", "--", "tbox"}, tc.args...)
		cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code || string(out) != tc.stdout || !strings.Contains(stderr.String(), tc.stderr) {
			t.Errorf("%s: stdout %q stderr %q err %v", tc.args, out, stderr.String(), err)
		}
	}
}
