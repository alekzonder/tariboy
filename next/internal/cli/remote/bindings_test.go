package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contract "github.com/alekzonder/tariboy/next/api/core"
	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/config"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	op "github.com/alekzonder/tariboy/next/libs/operationkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/sdk/go/core"
)

func TestSDKCatalog(t *testing.T) {
	bindings := sdkBindings(core.NewClient(nil))
	for _, b := range Builtins(nil) {
		if b.Method == "" {
			continue
		}
		binding, ok := bindings[b.Method]
		if !ok || (binding.operation != nil) != (b.Definition.Model == "operation") || (binding.request != nil) != (b.Definition.Model == "request") {
			t.Errorf("wrong or missing SDK binding for %s", b.Method)
		}
		delete(bindings, b.Method)
	}
	for key := range bindings {
		t.Errorf("extra SDK binding for %s", key)
	}
}

func bindingServer(t *testing.T, run func(context.Context, string, json.RawMessage) (any, error)) config.Config {
	t.Helper()
	c := isolated(t)
	var reg rpckit.Registry
	reg.SetFallback(run)
	mux := http.NewServeMux()
	mux.Handle("/rpc", &reg)
	mux.HandleFunc("/openrpc.json", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, contract.OpenRPC) })
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	t.Setenv("TARIBOY_RPC_URL", s.URL+"/rpc")
	c.Mode, c.Listen = "local", s.Listener.Addr().String()
	return c
}

func TestRunSDKParams(t *testing.T) {
	var calls atomic.Int32
	c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		calls.Add(1)
		if rpckit.APIVersion(ctx) != core.Version {
			t.Error("wrong SDK version", m)
		}
		var want string
		switch m {
		case "core.agent.update":
			want = `{"capabilities":[],"interactive":false,"model":"","name":"worker","timeout_seconds":0}`
		case "core.thread.update":
			want = `{"harness_options":{"nested":[9007199254740993,{}]},"id":"t","title":""}`
		case "daemon.operation.cancel":
			want = `{"id":9007199254740993}`
		default:
			t.Error(m)
		}
		if string(p) != want {
			t.Errorf("got %s, want %s", p, want)
		}
		return struct{}{}, nil
	})
	cmds := Builtins(nil)
	for name, params := range map[string]map[string]any{
		"agent update":     {"name": "worker", "model": "", "capabilities": []string{}, "interactive": false, "timeout_seconds": 0},
		"thread update":    {"id": "t", "title": "", "harness_options": json.RawMessage(`{"nested":[9007199254740993,{}]}`)},
		"operation cancel": {"id": int64(9007199254740993)},
	} {
		b := cmds[name]
		if err := b.RunSDK(t.Context(), c, params, Options{}, nil, io.Discard, io.Discard); err != nil {
			t.Error(err)
		}
		params["unknown"] = false
		if err := b.RunSDK(t.Context(), c, params, Options{}, nil, io.Discard, io.Discard); err == nil {
			t.Error("silently dropped field", name)
		}
	}
	if calls.Load() != 3 {
		t.Error("unexpected requests", calls.Load())
	}
}

func TestRunSDKOperationReceipt(t *testing.T) {
	var starts atomic.Int32
	c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		if rpckit.APIVersion(ctx) != core.Version {
			t.Error("wrong SDK version", m)
		}
		switch m {
		case "daemon.operation.preview":
			return json.RawMessage(`{"permissions":{"methods":["core.agent.list"]},"digest":"previewed"}`), nil
		case "daemon.operation.start":
			starts.Add(1)
			var q core.DaemonOperationStartParams
			if json.Unmarshal(p, &q) != nil {
				t.Error(string(p))
			}
			if q.Method == "core.module.install" {
				if q.Digest == nil || *q.Digest != "previewed" || !strings.Contains(string(q.Params), `"approved":{"methods":["core.agent.list"]},"path":"/`) {
					t.Error(string(p))
				}
				return json.RawMessage(`{"operation_id":9007199254740993}`), nil
			}
			return struct{}{}, nil
		}
		return nil, fmt.Errorf("unexpected method %s", m)
	})
	cmds := Builtins(nil)
	opt := Options{Machine: true, Detach: true}
	var out strings.Builder
	err := cmds["module install"].RunSDK(t.Context(), c, map[string]any{"path": "."}, opt, strings.NewReader("yes\n"), &out, io.Discard)
	if err != nil || out.String() != `{"operation_id":9007199254740993}`+"\n" {
		t.Fatal(out.String(), err)
	}
	err = cmds["image pull"].RunSDK(t.Context(), c, map[string]any{"ref": "demo"}, opt, nil, io.Discard, io.Discard)
	if d, ok := errors.AsType[*dk.Diagnostic](err); !ok || d.Code != "operation.unconfirmed" || starts.Load() != 2 {
		t.Fatal(err, starts.Load())
	}
}

func TestRunSDKDynamicAndExplicitRPC(t *testing.T) {
	c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		version := rpckit.APIVersion(ctx)
		switch m {
		case "daemon.discover":
			if version != core.Version {
				t.Error("unversioned discovery")
			}
			return json.RawMessage(`{"methods":[{"name":"demo.api.ping","params":{},"result":{}}],"commands":[
    {"path":["demo","ping"],"method":"demo.api.ping"},
    {"path":["demo","count"],"method":"demo.api.ping","definition":{"path":"demo.count","summary":"Count","model":"operation"}},
    {"path":["demo","bad"],"method":"demo.api.ping","definition":{"path":"demo.bad","summary":"Conflict","model":"request","fields":[{"key":"config","name":"config","type":"string"}]}}]}`), nil
		case "daemon.operation.start":
			if version != core.Version || !strings.Contains(string(p), `"method":"demo.api.ping","params":{}`) {
				t.Error(version, string(p))
			}
			return json.RawMessage(`{"operation_id":7}`), nil
		case "demo.api.ping", "core.agent.list":
			if version != "" || string(p) != `{"value":9007199254740993}` {
				t.Error(version, string(p))
			}
			return "raw", nil
		}
		return nil, fmt.Errorf("unexpected method %s", m)
	})
	ctx := WithWorkspace(t.Context())
	dynamic, err := DiscoverSDK(ctx, c, "demo")
	if err != nil || len(dynamic) != 2 {
		t.Fatal(dynamic, err)
	}
	for _, test := range []struct {
		cmd    Binding
		params map[string]any
		want   string
	}{
		{dynamic["demo count"], map[string]any{}, `{"operation_id":7}`},
		{dynamic["demo ping"], map[string]any{"params": json.RawMessage(`{"value":9007199254740993}`)}, `"raw"`},
		{Builtins(nil)["rpc call"], map[string]any{"method": "core.agent.list", "params": json.RawMessage(`{"value":9007199254740993}`)}, `"raw"`},
	} {
		var out strings.Builder
		err = test.cmd.RunSDK(ctx, c, test.params, Options{Machine: true, Detach: test.cmd.Definition.Model == "operation"}, nil, &out, io.Discard)
		if err != nil || out.String() != test.want+"\n" {
			t.Fatal(test.cmd.Method, out.String(), err)
		}
	}
}

func TestRunSDKOperationFollow(t *testing.T) {
	var watches, pages atomic.Int32
	c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		if m != "daemon.unwatch" && rpckit.APIVersion(ctx) != core.Version {
			t.Error(m, rpckit.APIVersion(ctx))
		}
		switch m {
		case "daemon.watch":
			peer := rpckit.PeerFromContext(ctx)
			if watches.Add(1) == 1 {
				go peer.Close()
				return true, nil
			}
			var req struct{ ID, Method string }
			if json.Unmarshal(p, &req) != nil || req.Method != inspect {
				t.Error(string(p))
			}
			return true, peer.Notify(ctx, "daemon.changed", map[string]any{"id": req.ID, "result": op.Operation{ID: 7, Status: "succeeded", Seq: 3, Result: json.RawMessage(`{"count":3}`)}})
		case "daemon.operation.inspect":
			return op.Operation{ID: 7, Status: "running", Seq: 1, Stage: "Counting"}, nil
		case "daemon.operation.logs":
			var q core.DaemonOperationLogsParams
			if json.Unmarshal(p, &q) != nil || q.Id != 7 || q.After == nil || *q.After != int64(pages.Add(1)) {
				return nil, errors.New("bad log cursor")
			}
			return []op.Event{{OperationID: 7, Seq: *q.After + 1, Level: "INFO", Message: "progress"}}, nil
		case "daemon.unwatch":
			return true, nil
		}
		return nil, fmt.Errorf("unexpected method %s", m)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var b Binding
	b.Definition.Path = "operation.follow"
	var out strings.Builder
	err := b.RunSDK(ctx, c, map[string]any{"id": int64(7)}, Options{Machine: true}, nil, &out, io.Discard)
	if err != nil || pages.Load() != 2 || watches.Load() != 2 || strings.Count(out.String(), "progress") != 2 || !strings.Contains(out.String(), `"count":3`) {
		t.Fatal(out.String(), err, watches.Load(), pages.Load())
	}
}

func TestRunSDKRejectsIncompletePreview(t *testing.T) {
	for _, preview := range []string{`{"digest":"abc"}`, `{"digest":"abc","permissions":null}`, `{"digest":"abc","permissions":{"unrecognized":["grant"]}}`} {
		c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
			if m != "daemon.operation.preview" {
				t.Error("started without exact permissions", m)
			}
			return json.RawMessage(preview), nil
		})
		err := Builtins(nil)["module install"].RunSDK(t.Context(), c, map[string]any{"path": ".", "approved": map[string]any{}}, Options{Detach: true}, nil, io.Discard, io.Discard)
		if err == nil {
			t.Error("accepted malformed preview", preview)
		}
	}
}

func TestSDKCatalogDispatch(t *testing.T) {
	calls := make(chan string, 1)
	c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		version := core.Version
		switch m {
		case "core.registry.login", "core.registry.logout":
			version = "1.15.0"
		case "core.thread.history-page":
			version = "1.14.0"
		case "core.thread.archive", "core.thread.restore", "core.thread.list", "core.thread.page":
			version = "1.11.0"
		}
		if strings.HasPrefix(m, "core.library.") || m == "core.thread.configure" || m == "core.thread.environment" || strings.Contains(string(p), `"environment"`) {
			version = "1.13.0"
		}
		if rpckit.APIVersion(ctx) != version {
			t.Error("wrong SDK version", m)
		}
		calls <- m
		return json.RawMessage("null"), nil
	})
	conn, err := Connection(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	bindings := sdkBindings(core.NewClient(conn))
	enc := output.New(io.Discard, true, false, nil)
	for _, b := range Builtins(nil) {
		if b.Method == "" {
			continue
		}
		p := map[string]any{}
		for _, field := range b.Definition.Fields {
			if field.Repeatable {
				p[field.Key] = []string{}
				continue
			}
			switch field.Type {
			case "string":
				p[field.Key] = "test"
			case "int", "int64":
				p[field.Key] = 1
			case "bool":
				p[field.Key] = false
			case "object":
				p[field.Key] = map[string]any{}
				if field.Key == "library_ref" || field.Key == "ref" {
					p[field.Key] = map[string]any{"kind": "skill", "path": "skills/demo", "source_id": "my", "revision": "hash"}
				}
			default:
				t.Fatal(b.Method, field.Type)
			}
		}
		if b.Method == "core.registry.login" {
			p["password"] = "fixture"
		}
		binding := bindings[b.Method]
		if b.Definition.Model == "operation" {
			if _, err := binding.operation(p); err != nil {
				t.Error(b.Method, err)
			}
			continue
		}
		if err := binding.request(t.Context(), p, false, enc); err != nil {
			t.Fatal(b.Method, err)
		}
		if got := <-calls; got != b.Method {
			t.Errorf("%s dispatched to %s", b.Method, got)
		}
	}
}

func TestLibraryPullVersion(t *testing.T) {
	c := bindingServer(t, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		want := core.Version
		if strings.Contains(string(p), `"replace_digest"`) {
			want = "1.13.0"
		}
		if m != "core.image.pull" || rpckit.APIVersion(ctx) != want {
			t.Error(m, string(p), rpckit.APIVersion(ctx))
		}
		return json.RawMessage("null"), nil
	})
	conn, err := Connection(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	client := core.NewClient(conn)
	empty := ""
	for _, digest := range []*string{nil, &empty} {
		if _, err := client.Core.Image.Pull(t.Context(), core.CoreImagePullParams{Ref: "demo", ReplaceDigest: digest}); err != nil {
			t.Fatal(err)
		}
	}
}
