package sdk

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
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const preset = "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"

func TestTelemetry(t *testing.T) {
	var lookups, writes, uploads atomic.Int32
	r := new(rpckit.Registry)
	parents := make(chan string, 8)
	r.SetFallback(func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		writes.Add(1)
		parents <- rpckit.Traceparent(ctx)
		return true, nil
	})
	batches := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Authorization") != "Bearer private" {
			t.Error("wrong credential")
		}
		switch q.URL.Path {
		case "/prefix/openrpc.json":
			catalog(w, "1.0.0")
		case "/prefix/rpc":
			r.ServeHTTP(w, q)
		case "/prefix/telemetry":
			if q.Header.Get("Traceparent") != "" {
				t.Error("recursive telemetry")
			}
			if q.Method == "GET" {
				n := lookups.Add(1)
				fmt.Fprintf(w, `{"instance":"daemon.%d","tracing":%t,"logs":true,"log_level":"DEBUG"}`, n, n == 1)
				return
			}
			if q.Header.Get("X-Tariboy-Instance") != fmt.Sprintf("daemon.%d", lookups.Load()) {
				t.Error("wrong instance")
			}
			b, _ := io.ReadAll(q.Body)
			batches <- string(b)
			if uploads.Add(1) == 4 {
				w.WriteHeader(403)
				return
			}
			w.WriteHeader(204)
		default:
			t.Error(q.URL.Path)
		}
	}))
	defer srv.Close()
	c := client(t, srv.URL+"/prefix", Options{Bearer: "private", Telemetry: true})
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	seen := map[string]bool{}
	for i, req := range []context.Context{ctx, WithWebSocket(ctx), ctx} {
		name := "cli.rpc.call"
		if i == 2 {
			name = "cli.stream.subscribe"
			_, err := Watch(req, c, "core.list", nil, func(bool) {}, func(error) {})
			check(t, err)
		} else {
			check(t, c.Call(req, "core.write", map[string]string{"value": "private"}, nil))
		}
		parent, b := await(t, parents), await(t, batches)
		var records []struct {
			Name    string
			TraceID string `json:"trace_id"`
			SpanID  string `json:"span_id"`
		}
		check(t, json.Unmarshal([]byte(b), &records))
		if len(records) != 3 || records[1].Name != name || seen[parent] || len(parent) != 55 || strings.Contains(b, "private") || strings.Contains(b, "core.") {
			t.Fatal(parent, b)
		}
		for _, row := range records {
			if parent != "00-"+row.TraceID+"-"+row.SpanID+"-01" {
				t.Fatal(parent, b)
			}
		}
		seen[parent] = true
	}
	check(t, c.Refresh(ctx))
	for range 2 {
		check(t, c.Call(rpckit.WithTraceparent(ctx, preset), "core.write", nil, nil))
		if p := await(t, parents); p != "" {
			t.Fatal(p)
		}
	}
	if b := await(t, batches); strings.Contains(b, "trace_id") || !strings.Contains(b, "operation.finished") {
		t.Fatal(b)
	}
	if writes.Load() != 5 || lookups.Load() != 2 || uploads.Load() != 4 {
		t.Fatal(writes.Load(), lookups.Load(), uploads.Load())
	}
}

func TestTelemetryFailureIsolated(t *testing.T) {
	for _, mode := range []string{"off", "invalid", "slow", "redirect", "denied"} {
		t.Run(mode, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				switch q.URL.Path {
				case "/openrpc.json":
					catalog(w, "1.0.0")
				case "/rpc":
					if q.Header.Get("Traceparent") != "" {
						t.Error("parent while off")
					}
					writes.Add(1)
					fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":true}`)
				case "/telemetry":
					if q.Method != "GET" {
						t.Error("unexpected upload")
						return
					}
					switch mode {
					case "slow":
						select {
						case <-q.Context().Done():
						case <-time.After(2 * time.Second):
							t.Error("telemetry did not time out")
						}
					case "redirect":
						http.Redirect(w, q, "/untrusted", http.StatusTemporaryRedirect)
					case "denied":
						w.WriteHeader(401)
					case "invalid":
						fmt.Fprint(w, `{"tracing":true,"instance":"bad header"}`)
					default:
						fmt.Fprint(w, `{"instance":"off","tracing":false,"logs":false}`)
					}
				default:
					t.Error("redirect followed")
				}
			}))
			defer srv.Close()
			c := client(t, srv.URL, Options{Bearer: "private", Telemetry: true})
			ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
			check(t, c.Call(rpckit.WithTraceparent(ctx, preset), "core.write", nil, nil))
			if writes.Load() != 1 {
				t.Fatal(writes.Load())
			}
		})
	}
}

func TestParallelTelemetry(t *testing.T) {
	r := new(rpckit.Registry)
	var batches atomic.Int32
	mux := http.NewServeMux()
	mux.Handle("/rpc", r)
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { catalog(w, "1.0.0") })
	mux.HandleFunc("GET /telemetry", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"instance":"daemon","tracing":true,"logs":false}`)
	})
	mux.HandleFunc("POST /telemetry", func(w http.ResponseWriter, q *http.Request) {
		batches.Add(1)
		w.WriteHeader(404)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(t, srv.URL, Options{Anonymous: true, Telemetry: true})
	ctx := WithWebSocket(rpckit.WithAPIVersion(t.Context(), "1.0.0"))
	check(t, c.Refresh(ctx))
	// Hold all replies until each RPC has reached the same socket.
	parents := make(chan string, 4)
	ready := make(chan struct{})
	var arrived atomic.Int32
	r.SetFallback(func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		if arrived.Add(1) == 4 {
			close(ready)
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return rpckit.Traceparent(ctx), nil
	})
	for range 4 {
		go func() {
			var parent string
			if err := c.Call(ctx, "core.list", nil, &parent); err != nil {
				t.Error(err)
			}
			parents <- parent
		}()
	}
	seen := map[string]bool{}
	for range 4 {
		p := await(t, parents)
		if len(p) != 55 || seen[p] {
			t.Fatalf("invalid or duplicate parent %q", p)
		}
		seen[p] = true
	}
	var retired string
	check(t, c.Call(rpckit.WithTraceparent(ctx, preset), "core.list", nil, &retired))
	if retired != "" || batches.Load() == 0 {
		t.Fatal(retired, batches.Load())
	}
}

func TestSubscriptionUploadDoesNotHoldGate(t *testing.T) {
	r := new(rpckit.Registry)
	r.SetFallback(func(context.Context, string, json.RawMessage) (any, error) { return true, nil })
	mux := http.NewServeMux()
	mux.Handle("/rpc", r)
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { catalog(w, "1.0.0") })
	mux.HandleFunc("GET /telemetry", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"instance":"daemon","tracing":true,"logs":false}`)
	})
	started := make(chan struct{})
	release := make(chan struct{})
	mux.HandleFunc("POST /telemetry", func(w http.ResponseWriter, q *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	defer close(release)
	c := client(t, srv.URL, Options{Anonymous: true, Telemetry: true})
	ctx := rpckit.WithAPIVersion(t.Context(), "1.0.0")
	result := make(chan error, 1)
	go func() {
		_, err := Watch(ctx, c, "core.list", nil, func(bool) {}, func(error) {})
		result <- err
	}()
	await(t, started)
	short, cancel := context.WithTimeout(ctx, 90*time.Millisecond)
	defer cancel()
	check(t, c.Call(short, "core.list", nil, nil))
	check(t, await(t, result))
}
