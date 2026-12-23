package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestAgentTool(t *testing.T) {
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "tool"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_TOOLS_SOCKET", l.Addr().String())
	t.Setenv("TARIBOY_TOOLS_TOKEN", "token")
	var reg rpckit.Registry
	if err := rpckit.Register(&reg, "core.tool.call", func(_ context.Context, in struct {
		Name   string
		Params json.RawMessage
	}) (string, error) {
		return in.Name + string(in.Params), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "core.tool.list", func(context.Context, struct{}) ([]string, error) {
		return []string{"sample.ping"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer token" {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		reg.ServeHTTP(w, q)
	})}
	defer srv.Close()
	go srv.Serve(l)
	var out bytes.Buffer
	if err := tool([]string{"sample.ping"}, &out); err != nil || out.String() != "\"sample.ping{}\"\n" {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	const nested = `{"input":{"numbers":[1,2]}}`
	var got string
	if err := tool([]string{"sample.ping", nested}, &out); err != nil || json.Unmarshal(out.Bytes(), &got) != nil || got != "sample.ping"+nested {
		t.Fatalf("nested JSON: %s, %v", out.String(), err)
	}
	if err := Main([]string{"tool", "sample.ping", "{"}); err == nil {
		t.Fatal("accepted malformed JSON")
	}
	out.Reset()
	if err := tool([]string{"list"}, &out); err != nil || out.String() != "[\"sample.ping\"]\n" {
		t.Fatalf("list: %s, %v", out.String(), err)
	}
	if err := Main([]string{"tool", "list"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_TOOLS_TOKEN", "expired")
	if err := tool([]string{"sample.ping"}, &out); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestMainIncompleteArguments(t *testing.T) {
	for _, args := range [][]string{
		nil, {"session", "extra"}, {"tool"}, {"tool", "list", "{}"},
		{TmuxSupervisorMode}, {TmuxSupervisorMode, "--log"},
		{TmuxSupervisorMode, "session", "status", "--"},
		{TmuxSupervisorMode, "session", "status", "--locked", "--"},
	} {
		if err := Main(args); err == nil {
			t.Errorf("accepted arguments %q", args)
		}
	}
}
