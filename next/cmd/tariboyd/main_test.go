package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/version"
)

func TestDaemonFlags(t *testing.T) {
	if arg := os.Getenv("TARIBOYD_TEST_ARG"); arg != "" {
		os.Args = []string{"tariboyd", arg}
		main()
		os.Exit(0)
	}
	home, err := os.MkdirTemp("/tmp", "flags-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	t.Setenv("TARIBOY_BASE_DIR", home+"/base")
	t.Setenv("TARIBOY_RUNTIME_DIR", home+"/run")
	t.Setenv("TARIBOY_CONFIG", home+"/missing")
	for arg, want := range map[string]string{"--auth-schema": "1", "--version": version.Version, "--help": "-base-dir", "--invalid": "tariboyd:"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDaemonFlags$")
		cmd.Env = append(os.Environ(), "TARIBOYD_TEST_ARG="+arg)
		out, err := cmd.CombinedOutput()
		if (err != nil) != (arg == "--invalid") || !strings.Contains(string(out), want) {
			t.Errorf("%s: %q, %v", arg, out, err)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	if err := os.Mkdir(home+"/base", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home+"/base/legacy", nil, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDaemonFlags$")
	cmd.Env = append(os.Environ(), "TARIBOYD_TEST_ARG=--listen=", "TARIBOY_CONFIG=")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "missing VERSION") {
		t.Fatalf("legacy base: %s %v", out, err)
	}
	if _, err := os.Stat(home + "/run"); !os.IsNotExist(err) {
		t.Fatal("created runtime before format check", err)
	}
}
