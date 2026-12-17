package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
)

func TestRegistryCommandsHelpMatchesDaemon(t *testing.T) {
	isolate(t) // Changes the process environment.
	out, errOut, code := runCLI(t, "--help-json")
	if code != 0 || errOut != "" {
		t.Fatalf("--help-json: code=%d stderr=%q", code, errOut)
	}
	var cli map[string]any
	if err := json.Unmarshal([]byte(out), &cli); err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(commands.BuildRegistry(), &dispatch.Ctx{})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/help.json", nil))
	var daemon struct{ Result map[string]any }
	if err := json.Unmarshal(w.Body.Bytes(), &daemon); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"push", "pull", "login"} {
		if cli[path] == nil || !reflect.DeepEqual(cli[path], daemon.Result[path]) {
			t.Errorf("%s help: CLI=%v daemon=%v", path, cli[path], daemon.Result[path])
		}
	}
}

func TestRegistryCommandsWithoutDaemon(t *testing.T) {
	isolate(t) // Changes the process environment.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runCLI(t, "login", srv.URL, "--token-file", token, "--json")
	if code != 0 || errOut != "" || out != `{"logged_in":true,"registry":"`+srv.URL+`"}`+"\n" {
		t.Fatalf("login: code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	out, errOut, code = runCLI(t, "login", srv.URL, "--token-file", token)
	if code != 0 || errOut != "" || out != "logged_in: true\nregistry: "+srv.URL+"\n" {
		t.Fatalf("login: code=%d stdout=%q stderr=%q", code, out, errOut)
	}

	for _, tc := range []struct {
		verb, ref, url, want string
	}{
		{"push", "BAD", srv.URL, `error (bad_ref): invalid image name "BAD" (allowed: a-z 0-9 . _ -)`},
		{"pull", "BAD", srv.URL, `error (bad_ref): invalid image name "BAD" (allowed: a-z 0-9 . _ -)`},
		{"pull", "sample", "https://other.invalid", "error (not_logged_in): no credentials for https://other.invalid (run: tariboy login https://other.invalid)"},
		{"push", "sample", srv.URL, "error (push_failed): image sample:latest not found locally (build it first)"},
		{"pull", "sample", srv.URL, "error (pull_failed): registry returned 404 Not Found"},
	} {
		out, errOut, code := runCLI(t, tc.verb, tc.ref, "--registry", tc.url)
		if code != 1 || out != "" || errOut != tc.want+"\n" {
			t.Errorf("%s %s: code=%d stdout=%q stderr=%q, want %s", tc.verb, tc.ref, code, out, errOut, tc.want)
		}
	}
}
