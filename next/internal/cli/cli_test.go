package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/version"
)

func TestOffline(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TARIBOY_CONFIG", filepath.Join(home, "missing"))
	for input, want := range map[string]string{
		"version": version.Version, "--version": version.Version, "--json version": "\"version\"",
		"help update": "--cleanup", "rollback --help": "tariboy rollback",
		"help": "daemon start", "agent --help": "agent", "help module install": "install", "completion bash": "iteration",
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), strings.Fields(input), strings.NewReader(""), &out, &out); err != nil || !strings.Contains(out.String(), want) {
			t.Errorf("%s: %s %v", input, &out, err)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}
func TestOptions(t *testing.T) {
	args := []string{"--base-dir", "/tmp/data", "--proxy=false", "agent", "list", "--watch", "--json"}
	o, err := parse(args)
	if err != nil || !o.machine || !o.watch || strings.Join(o.config, " ") != "--base-dir /tmp/data --proxy=false" || strings.Join(o.command, " ") != "agent list" {
		t.Fatal(o, err)
	}
}
func TestOfflineError(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "cli-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("HOME", root)
	t.Setenv("TARIBOY_CONFIG", "")
	t.Setenv("TARIBOY_RPC_URL", "")
	t.Setenv("TARIBOY_BASE_DIR", filepath.Join(root, "data"))
	t.Setenv("TARIBOY_RUNTIME_DIR", root)
	var out bytes.Buffer
	err = Run(t.Context(), []string{"agent", "list"}, strings.NewReader(""), &out, &out)
	if err == nil || !strings.Contains(err.Error(), "daemon start") {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}

func TestVersionIsOnlyTopLevel(t *testing.T) {
	o, err := parse([]string{"agent", "remove", "--version"})
	if err == nil && strings.Join(o.command, " ") != "agent remove --version" {
		t.Fatal(o)
	}
}

func TestAliasAndHelp(t *testing.T) {
	for _, args := range [][]string{{"--version", "agent", "remove"}, {"module", "uninstall", "--version", "--purge"}} {
		if _, err := parse(args); err == nil {
			t.Error("allowed mixed version invocation", args)
		}
	}
	var out bytes.Buffer
	if err := help([]string{"iteration"}, &out); err != nil || !strings.Contains(out.String(), "attach") {
		t.Fatal(&out, err)
	}
}
