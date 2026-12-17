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
	t.Setenv("TARIBOY_TOOLS_TOKEN", "expired")
	if err := tool([]string{"sample.ping"}, &out); err == nil {
		t.Fatal("expired token accepted")
	}
}
