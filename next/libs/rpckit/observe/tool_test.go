package observe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func toolSocket(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: handler}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	return path
}

func TestToolClient(t *testing.T) {
	for _, tc := range []struct {
		method, grant, action string
		params                any
	}{
		{"core.tool.list", "core.tool.list", "tool.rpc.call", struct{}{}},
		{"core.tool.call", "sample.show", "tool.rpc.invoke", map[string]any{"name": "sample.show", "params": "private"}},
		{"core.mail.send", "mail", "tool.rpc.mail", map[string]any{"body": "private"}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			parents := make(chan string, 2)
			batches := make(chan []byte, 2)
			path := toolSocket(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer private-token" {
					t.Error("wrong bearer")
				}
				if r.URL.Path == "/rpc" {
					parents <- r.Header.Get("Traceparent")
					var q struct{ ID int }
					_ = json.NewDecoder(r.Body).Decode(&q)
					fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":"private-response"}`, q.ID)
					return
				}
				if r.URL.Path != "/telemetry" || r.Header.Get("Traceparent") != "" || r.Header.Get("X-Tariboy-Grant") != tc.grant {
					t.Error("wrong telemetry headers")
				}
				if r.Method == http.MethodGet {
					io.WriteString(w, `{"tracing":true,"logs":true,"log_level":"DEBUG"}`)
					return
				}
				if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
					t.Error("wrong upload")
				}
				data, _ := io.ReadAll(r.Body)
				batches <- data
				w.WriteHeader(http.StatusForbidden)
			})
			c := NewToolClient(path, "private-token")
			defer c.Close()
			var previous string
			for range 2 {
				var out string
				if err := c.Call(t.Context(), tc.method, tc.params, &out); err != nil || out != "private-response" {
					t.Fatal(err, out)
				}
				if len(parents) != 1 || len(batches) != 1 {
					t.Fatal("missing call or batch")
				}
				parent, data := <-parents, <-batches
				var rows []record
				if len(parent) != 55 || parent == previous || json.Unmarshal(data, &rows) != nil || len(rows) != 3 || strings.Contains(string(data), "private") || strings.Contains(string(data), "sample.show") {
					t.Fatal("invalid records", parent, string(data))
				}
				previous = parent
				for _, row := range rows {
					if row.Service != "tool" || row.TraceID != parent[3:35] || row.SpanID != parent[36:52] || row.Kind == "span" && row.Name != tc.action {
						t.Fatal(row)
					}
				}
			}
		})
	}
}

func TestToolClientWithoutTracing(t *testing.T) {
	var calls, uploads, gets atomic.Int32
	path := toolSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Traceparent") != "" {
			t.Error("disabled parent leaked")
		}
		if r.URL.Path == "/rpc" {
			calls.Add(1)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet {
			switch gets.Add(1) {
			case 1:
				w.WriteHeader(http.StatusNoContent)
			case 2:
				io.WriteString(w, `{"logs":true,"log_level":"ERROR"}`)
			case 3:
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
					t.Error("unbounded discovery")
				}
			}
			return
		}
		uploads.Add(1)
		data, _ := io.ReadAll(r.Body)
		var rows []record
		if json.Unmarshal(data, &rows) != nil || len(rows) != 1 || rows[0].TraceID != "" || rows[0].Level != "ERROR" {
			t.Error(string(data))
		}
	})
	c := NewToolClient(path, "token")
	defer c.Close()
	const parent = "00-11111111111111111111111111111111-2222222222222222-01"
	ctx := rpckit.WithTraceparent(Extract(t.Context(), parent), parent)
	for _, grant := range []string{"sample.show", "sample.show", "sample.show", "sample.show\r\nX-Injected: yes"} {
		if err := c.Call(ctx, "core.tool.call", map[string]any{"name": grant}, nil); err == nil || err.Error() != "RPC HTTP status 403" {
			t.Fatal(err)
		}
	}
	if calls.Load() != 4 || gets.Load() != 3 || uploads.Load() != 1 {
		t.Fatal(calls.Load(), gets.Load(), uploads.Load())
	}
}

func TestToolCallShortDeadline(t *testing.T) {
	path := toolSocket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	c := NewToolClient(path, "token")
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "core.mail.list", struct{}{}, nil); err == nil || err.Error() != "RPC HTTP status 403" {
		t.Fatal(err)
	}
}

func TestBindToolLogsOnly(t *testing.T) {
	b := New("tool", Policy{Logs: true, LogLevel: "DEBUG"})
	_, end := b.Begin(t.Context(), "tool.rpc.mail")
	end(nil)
	id := "iter_11111111-2222-3333-4444-555555555555"
	data := BindTool(b.Drain(), "tool.rpc.mail", id)
	if strings.Count(string(data), id) != 2 || strings.Contains(string(data), "trace_id") {
		t.Fatal(string(data))
	}
	for _, bad := range []string{string(data), `[{"name":"tool.rpc.mail","agent_instance_id":"forged"}]`, `[{"name":"tool.rpc.mail"}] []`} {
		if BindTool([]byte(bad), "tool.rpc.mail", id) != nil {
			t.Fatal("accepted foreign identity or trailing data")
		}
	}
}
