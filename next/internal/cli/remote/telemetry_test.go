package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	contract "github.com/alekzonder/tariboy/next/api/core"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestCommandTelemetry(t *testing.T) {
	c := isolated(t)
	mux := http.NewServeMux()
	var reg rpckit.Registry
	var lookups, calls atomic.Int32
	parents := make(chan string, 4)
	reg.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		calls.Add(1)
		parents <- rpckit.Traceparent(ctx)
		if method == "daemon.watch" {
			return false, nil
		}
		return []string{}, nil
	})
	mux.Handle("/rpc", &reg)
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, contract.OpenRPC) })
	mux.HandleFunc("GET /telemetry", func(w http.ResponseWriter, q *http.Request) {
		lookups.Add(1)
		fmt.Fprint(w, `{"instance":"daemon.local","tracing":true,"logs":true,"log_level":"DEBUG"}`)
	})
	batches := make(chan string, 4)
	mux.HandleFunc("POST /telemetry", func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("X-Tariboy-Instance") != "daemon.local" {
			t.Error("no verified instance")
		}
		data, _ := io.ReadAll(q.Body)
		batches <- string(data)
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("TARIBOY_RPC_URL", srv.URL+"/rpc")
	c.Mode, c.Listen = "local", srv.Listener.Addr().String()
	ctx := WithWorkspace(t.Context())
	list := Builtins(nil)["agent list"]
	for i := range 4 {
		run := list.Run
		if i == 1 || i == 2 {
			run = list.RunSDK
		}
		var out, diagnostics strings.Builder
		watch := i == 3
		err := run(ctx, c, map[string]any{}, Options{Machine: true, Watch: watch}, nil, &out, &diagnostics)
		if watch {
			if err == nil || err.Error() != "watch rejected" || out.Len() != 0 {
				t.Fatal(err, out.String())
			}
		} else if err != nil || out.String() != "[]\n" {
			t.Fatal(err, out.String())
		}
		if diagnostics.Len() != 0 {
			t.Fatal("diagnostics on stderr")
		}
		if len(parents) != 1 {
			t.Fatal("expected one RPC")
		}
		parent := <-parents
		if len(parent) != 55 || len(batches) != 1 {
			t.Fatalf("call %d has parent %q and %d batches", i, parent, len(batches))
		}
		batch := <-batches
		name := "cli.rpc.call"
		if watch {
			name = "cli.stream.subscribe"
		}
		if !strings.Contains(batch, name) || !strings.Contains(batch, parent[3:35]) || strings.Contains(batch, "core.agent.list") || strings.Contains(batch, "watch rejected") {
			t.Fatal(batch)
		}
	}
	if calls.Load() != 4 || lookups.Load() != 3 {
		t.Fatal(calls.Load(), lookups.Load())
	}
}
