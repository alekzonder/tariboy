package moduleproto

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestProviderTelemetry(t *testing.T) {
	t.Run("enabled", func(t *testing.T) { providerTelemetry(t, true) })
	t.Run("disabled", func(t *testing.T) { providerTelemetry(t, false) })
}
func providerTelemetry(t *testing.T, on bool) {
	dir, err := os.MkdirTemp("/tmp", "provider-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := dir + "/s"
	t.Setenv(SocketEnv, socket)
	t.Setenv(TokenEnv, "PRIVATE")
	t.Setenv("TARIBOY_MODULE_TELEMETRY", "")
	if on {
		t.Setenv("TARIBOY_MODULE_TELEMETRY", `{"tracing":true,"logs":true,"log_level":"DEBUG"}`)
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var host, module rpckit.Registry
	batches := make(chan json.RawMessage, 8)
	if err = rpckit.Register(&host, "core.telemetry", func(ctx context.Context, in struct {
		Records json.RawMessage `json:"records"`
	}) (bool, error) {
		if rpckit.Traceparent(ctx) != "" {
			t.Error("telemetry recursion")
		}
		batches <- in.Records
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = rpckit.Register(&host, "core.callback", func(ctx context.Context, _ struct{}) (string, error) {
		return rpckit.Traceparent(ctx), nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = rpckit.Register(&module, "text.PRIVATE", func(ctx context.Context, _ struct{}) (string, error) {
		var out string
		err := rpckit.PeerFromContext(ctx).Call(ctx, "core.callback", nil, &out)
		return out, err
	}); err != nil {
		t.Fatal(err)
	}
	connected := make(chan *rpckit.Peer, 1)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := rpckit.Accept(w, r, &host)
		if err != nil {
			t.Error(err)
			return
		}
		connected <- p
		<-p.Done()
	})}
	go server.Serve(l)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, "sample", "1", &module) }()
	var peer *rpckit.Peer
	select {
	case peer = <-connected:
		defer peer.Close()
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	const traceID = "0123456789abcdef0123456789abcdef"
	const parentID = "1234567890abcdef"
	var callback string
	if err := peer.Call(rpckit.WithTraceparent(ctx, "00-"+traceID+"-"+parentID+"-01"), "text.PRIVATE", nil, &callback); err != nil {
		t.Fatal(err)
	}
	if !on {
		if callback != "" {
			t.Fatal("disabled provider sent a parent")
		}
		select {
		case <-batches:
			t.Fatal("disabled provider emitted telemetry")
		case <-time.After(300 * time.Millisecond):
		}
		return
	}
	if !strings.HasPrefix(callback, "00-"+traceID+"-") || len(callback) != 55 || callback[36:52] == parentID {
		t.Fatal("lost caller", callback)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatal("missing provider span")
		case data := <-batches:
			if strings.Contains(string(data), "PRIVATE") {
				t.Fatal("leaked data")
			}
			var rows []map[string]any
			if err := json.Unmarshal(data, &rows); err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				if row["name"] == "provider.rpc.call" && row["parent_span_id"] == parentID && row["span_id"] == callback[36:52] {
					return
				}
			}
		}
	}
}

func TestProviderObserverSkipsBackgroundTraffic(t *testing.T) {
	t.Setenv("TARIBOY_MODULE_TELEMETRY", `{"tracing":true,"logs":true,"log_level":"DEBUG"}`)
	ctx, b := providerObserver(t.Context())
	var r rpckit.Registry
	for _, method := range []string{"core.telemetry", "stream.text.watch"} {
		if err := rpckit.Register(&r, method, func(context.Context, struct{}) (bool, error) { return true, nil }); err != nil {
			t.Fatal(err)
		}
		if err := r.Call(ctx, method, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if data := b.Drain(); len(data) != 0 {
		t.Fatal(string(data))
	}
	ctx = rpckit.WithTraceparent(ctx, "00-11111111111111111111111111111111-2222222222222222-01")
	if err := r.Call(ctx, "stream.text.watch", nil, nil); err != nil {
		t.Fatal(err)
	}
	if data := b.Drain(); !strings.Contains(string(data), "provider.rpc.stream") {
		t.Fatal(string(data))
	}
}
