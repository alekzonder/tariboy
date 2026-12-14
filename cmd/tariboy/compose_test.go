package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/commands"
)

// Sequential because isolate changes the environment.
func TestComposeHelpMatchesDaemon(t *testing.T) {
	isolate(t)
	out, stderr, code := runCLI(t, "--help-json")
	var tree map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &tree) != nil {
		t.Fatalf("help: code=%d stderr=%q", code, stderr)
	}
	got, err := json.Marshal(tree["compose"])
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(commands.BuildRegistry().Tree()["compose"])
	if err != nil || string(got) != string(want) {
		t.Fatalf("CLI and daemon compose help differ: %v\nCLI %s\ndaemon %s", err, got, want)
	}
}

// Sequential because isolate changes the environment.
func TestComposeLocalOptions(t *testing.T) {
	runtime := isolate(t)
	sock := filepath.Join(runtime, "custom.sock")
	file := filepath.Join(t.TempDir(), "project.yaml")
	if err := os.WriteFile(file, []byte("version: 1\nagents:\n  dev: {image: basic:latest}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCompose := func(args ...string) string {
		t.Helper()
		out, stderr, code := runCLI(t, append([]string{"--socket", sock, "compose", "-f", file}, args...)...)
		if code != 0 || stderr != "" {
			t.Fatalf("%v: code=%d stdout=%q stderr=%q", args, code, out, stderr)
		}
		return out
	}
	if got := runCompose("validate"); got != file+": valid\n" {
		t.Fatalf("offline validation: %q", got)
	}
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/agents/dev/logs", func(w http.ResponseWriter, r *http.Request) {
		if tail := r.URL.Query().Get("tail"); tail != "200" {
			t.Errorf("default tail = %q", tail)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"events":[{"data":"logged"}]}}`))
	})
	mux.HandleFunc("POST /api/agents/dev/exec", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Prompt string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Prompt != "one,two three" {
			t.Errorf("exec prompt = %q, err=%v", body.Prompt, err)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	if got := runCompose("logs", "dev"); !strings.Contains(got, "logged") {
		t.Fatalf("logs: %q", got)
	}
	if got := runCompose("exec", "dev", "one,two", "three"); !strings.Contains(got, "exec dev") {
		t.Fatalf("exec: %q", got)
	}
}

// Sequential because isolate changes the environment.
func TestComposeUnpackPathPrecedence(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "positional.tgz")
	out, stderr, code := runCLI(t, "compose", "--archive", filepath.Join(dir, "flag.tgz"), "unpack", path)
	if code != 1 || out != "" || !strings.Contains(stderr, "problem(s) in "+path) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, stderr)
	}
}
