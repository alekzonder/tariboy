package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

var update = flag.Bool("update", false, "rewrite the package manifest")

func TestManifest(t *testing.T) {
	m := Manifest()
	generated, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	generated = append(generated, '\n')
	if _, err := moduleproto.Decode(bytes.NewReader(generated), m.Permissions); err != nil {
		t.Fatal(err)
	}
	const path = "../../module.json"
	if *update {
		if err := os.WriteFile(path, generated, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, generated) {
		t.Fatal("run go test ./internal/cli -run TestManifest -update")
	}
}

func TestOperatorAndBrokenEnvironment(t *testing.T) {
	for _, key := range markers {
		value, set := os.LookupEnv(key)
		if set {
			t.Setenv(key, value)
			os.Unsetenv(key)
		}
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "tariboy"), []byte(`#!/bin/sh
echo "$@" >> "$PATH/calls"
if [ "$2" = show ]; then echo '{"version":7}'; fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"update", "DEV-1", "--title", "$(no)", "--importance=-9"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"queue-mode", "DEV", "automatic"}, {"list", "--status", "waiting", "--waiting-for", "customer"}} {
		if err := Run(t.Context(), args, &out); err != nil {
			t.Fatal(args, err)
		}
	}
	for _, key := range markers {
		t.Setenv(key, "")
		if err := Run(t.Context(), []string{"list"}, &out); err == nil {
			t.Fatal(key)
		}
		os.Unsetenv(key)
	}
	data, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || string(data) != "tasks show DEV-1 --json\ntasks update DEV-1 --title $(no) --importance=-9 --expected-version=7\ntasks queue-mode DEV automatic\ntasks list --status waiting --waiting-for customer\n" {
		t.Fatalf("calls %s: %v", data, err)
	}
}

func TestAgentToolCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("/tmp", "ttasks-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("PATH", dir)
	t.Setenv("TARIBOY_TOOLS_SOCKET", filepath.Join(dir, "tools"))
	t.Setenv("TARIBOY_TOOLS_TOKEN", "test-token")
	ln, err := net.Listen("unix", os.Getenv("TARIBOY_TOOLS_SOCKET"))
	if err != nil {
		t.Fatal(err)
	}
	type toolCall struct {
		Name   string
		Params struct {
			Key        string
			Version    int64
			WaitingFor string `json:"waiting_for"`
		}
	}
	var reg rpckit.Registry
	if err := rpckit.Register(&reg, "core.tool.call", func(_ context.Context, call toolCall) (any, error) {
		switch call.Name {
		case "tasks.show":
			if call.Params.Key == "DEV-1" {
				return map[string]int{"version": 7}, nil
			}
			return struct{}{}, nil
		case "tasks.dismiss":
			if call.Params.Key == "DEV-1" && call.Params.WaitingFor == "bob" && call.Params.Version == 7 {
				return map[string]int{"version": 8}, nil
			}
		case "tasks.done":
			if call.Params.Key == "DEV-1" && call.Params.Version == 7 {
				return map[string]string{"status": "done"}, nil
			}
		}
		return nil, &rpckit.Error{Code: -32003, Message: "denied"}
	}); err != nil {
		t.Fatal(err)
	}
	host := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		reg.ServeHTTP(w, r)
	})}
	go host.Serve(ln)
	defer host.Close()

	var out bytes.Buffer
	if err := Run(ctx, []string{"done", "DEV-1", "--json"}, &out); err != nil || out.String() != "{\"status\":\"done\"}\n" {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := Run(ctx, []string{"dismiss", "DEV-1", "bob", "--json"}, &out); err != nil || out.String() != "{\"version\":8}\n" {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	if err := Run(ctx, []string{"dismiss", "DEV-1", "bob", "--expected-version=4"}, &out); err == nil || out.Len() != 0 {
		t.Fatal("retried stale dismissal", err)
	}
	if err := Run(ctx, []string{"done", "DEV-2"}, &out); err == nil || !strings.Contains(err.Error(), "missing task version") {
		t.Fatal(err)
	}
	err = Run(ctx, []string{"done", "DEV-1", "--expected-version=4"}, &out)
	if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32003 || out.Len() != 0 {
		t.Fatalf("explicit version should fail without retry or operator fallback: %q %v", out.String(), err)
	}
}

func TestHelpAndValidation(t *testing.T) {
	t.Setenv("TARIBOY_TOOLS_SOCKET", filepath.Join(t.TempDir(), "unused"))
	t.Setenv("TARIBOY_TOOLS_TOKEN", "unused")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Usage: ttasks"},
		{nil, "create <queue> <title>"},
		{[]string{"help"}, "ttasks help COMMAND"},
		{[]string{"help", "create"}, "ttasks create DEV "},
		{[]string{"create", "--help"}, "--parent DEV-2"},
		{[]string{"create", "--help"}, "Lower first within priority, default 0"},
		{[]string{"done", "--help"}, "--expected-version"},
		{[]string{"queue-mode", "--help"}, "comment-only"},
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), tc.args, &out); err != nil || !strings.Contains(out.String(), tc.want) ||
			strings.Contains(out.String(), "ttasks tasks ") || strings.Contains(out.String(), "--verbose") || strings.Contains(out.String(), "--debug") {
			t.Fatalf("%v: %q, %v", tc.args, out.String(), err)
		}
	}
	for _, args := range [][]string{{"invalid"}, {"queue-mode", "DEV", "bad"}, {"done"}, {"create", "DEV", "title", "--priority=P5"}} {
		var out bytes.Buffer
		if err := Run(t.Context(), args, &out); err == nil || out.Len() != 0 {
			t.Fatalf("accepted %v: %q", args, out.String())
		}
	}
}

func TestOfflineUsage(t *testing.T) {
	t.Setenv("TARIBOY_AGENT", "alice")
	t.Setenv("TARIBOY_TOOLS_SOCKET", "")
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"help", "create"}, &out); err != nil || !strings.Contains(out.String(), "Usage: ttasks create") {
		t.Fatal(out.String(), err)
	}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"create", "DEV-2", "что ты умеешь?", "--assignee", "tasker"}, []string{"task key", "queue", "create DEV ", "--parent DEV-2"}},
		{[]string{"create", "--queue=OPS-91", "title"}, []string{"create OPS ", "--parent OPS-91"}},
		{[]string{"create", "dev", "title"}, []string{"queue prefix", "DEV"}},
		{[]string{"create", "DEV"}, []string{"<title>", "ttasks create --help"}},
		{[]string{"craete"}, []string{"Did you mean ttasks create"}},
	} {
		out.Reset()
		err := Run(t.Context(), tc.args, &out)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), "что ты") {
			t.Fatalf("%v: %q, %v", tc.args, out.String(), err)
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: %v, want %q", tc.args, err, want)
			}
		}
	}
}
