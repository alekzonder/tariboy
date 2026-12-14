package modkit

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/stores"
)

func TestWorkflowSourceClientUnix(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"selectors", "close", "panic", "cancel", "revoke", "stop"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := filepath.Join(root, "workflows", "demo")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			catalog := stores.New(storetest.Open(t).DB, t.TempDir(), nil)
			if _, err := catalog.Add(t.Context(), "team", root, ""); err != nil {
				t.Fatal(err)
			}
			reg := plugins.NewTokenRegistry(nil)
			token, err := reg.Mint(plugins.Identity{Name: "reader", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermStoresWorkflowsRead}})
			if err != nil {
				t.Fatal(err)
			}
			api := moduleapi.New(moduleapi.Config{Tokens: reg, Stores: catalog, Log: slog.New(slog.DiscardHandler)})
			defer api.StopOperations()
			client := NewClient(serveUnix(t, api), token)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if action == "selectors" {
				for selector, want := range map[string]CoreError{
					"team":         {Status: 400, Code: "bad_store", Msg: `invalid Store selector "team" (want store/workflow)`},
					"other/demo":   {Status: 404, Code: "store_not_found", Msg: "Store not found: other"},
					"team/missing": {Status: 500, Code: "internal", Msg: "internal error, see daemon log"},
				} {
					_, err := client.OpenWorkflowSource(ctx, selector)
					if !reflect.DeepEqual(err, &want) {
						t.Fatalf("%s: got %#v, want %#v", selector, err, want)
					}
				}
				return
			}
			lease, err := client.OpenWorkflowSource(ctx, "team/demo")
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
				if info.Reused {
					t.Error("check reused connection")
				}
			}}
			if err := lease.Check(httptrace.WithClientTrace(ctx, trace)); err != nil || lease.Path != dir {
				t.Fatalf("path %q, check %v", lease.Path, err)
			}
			switch action {
			case "close":
				var wg sync.WaitGroup
				for range 2 {
					wg.Go(func() {
						if err := lease.Close(); err != nil {
							t.Error(err)
						}
					})
				}
				wg.Wait()
			case "panic":
				func() {
					defer func() {
						if recover() != "boom" {
							t.Error("missing panic")
						}
					}()
					defer lease.Close()
					panic("boom")
				}()
				next, err := client.OpenWorkflowSource(ctx, "team/demo")
				if err != nil {
					t.Fatal(err)
				}
				defer next.Close()
			case "cancel":
				cancel()
			case "stop":
				api.StopOperations()
			case "revoke":
				reg.Revoke(token)
			}
			if err := lease.Check(t.Context()); err == nil {
				t.Fatal("checked dead lease")
			}
		})
	}
}

const (
	sourceReply = `{"ok":true,"result":{"id":"a1","path":"/demo"}}`
	sourceAck   = `{"ok":true,"result":{"id":"a1"}}`
	sourceBusy  = `{"ok":false,"error":{"code":"store_busy","message":"busy"}}`
)

func TestWorkflowSourceClientDeadline(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"busy", "headers", "partial", "partial error", "check", "cancel between", "cancel waiting"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if stage == "cancel waiting" {
					time.AfterFunc(time.Second, cancel)
				}
				var bodies []*operationBody
				calls := 0
				client := operationClient(func(req *http.Request) (*http.Response, error) {
					calls++
					if calls > 6 {
						t.Fatal("unexpected retry")
					}
					body := new(operationBody)
					status := 200
					switch {
					case stage == "headers" || stage == "cancel waiting":
						<-req.Context().Done()
						return nil, req.Context().Err()
					case stage == "cancel between":
						cancel()
						status = 409
						body.Reader = strings.NewReader(sourceBusy)
					case stage == "busy" && calls <= 4:
						<-time.After(10 * time.Second)
						status = 409
						body.Reader = strings.NewReader(sourceBusy)
					case stage == "partial error":
						status = 409
						body.hold(req, sourceBusy)
					case stage == "partial" || stage == "check" && calls == 2:
						body.hold(req, `{"ok":true`)
					case stage == "busy" && calls == 6:
						body.Reader = strings.NewReader(sourceAck)
					default:
						body.hold(req, sourceReply+"\n")
					}
					bodies = append(bodies, body)
					return &http.Response{StatusCode: status, Body: body}, nil
				})
				start := time.Now()
				lease, err := client.OpenWorkflowSource(ctx, "team/demo")
				if err == nil {
					defer lease.Close()
					if stage == "busy" {
						if calls != 5 || time.Since(start) != 40*time.Second {
							t.Fatalf("calls %d after %v", calls, time.Since(start))
						}
						<-time.After(time.Minute)
					}
					err = lease.Check(ctx)
					lease.Close()
				}
				switch stage {
				case "busy":
					if err != nil || calls != 6 {
						t.Fatalf("check = %v, calls %d", err, calls)
					}
				case "cancel between", "cancel waiting":
					if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) > time.Second {
						t.Fatalf("cancel = %v after %v, calls %d", err, time.Since(start), calls)
					}
				default:
					if !errors.Is(err, context.DeadlineExceeded) || !IsUnreachable(err) || time.Since(start) != callTimeout {
						t.Fatalf("error %v after %v", err, time.Since(start))
					}
				}
				synctest.Wait()
				for i, body := range bodies {
					if body.closes != 1 {
						t.Errorf("body %d closed %d times", i, body.closes)
					}
				}
			})
		})
	}
}

func TestWorkflowSourceClientProtocol(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		check  bool
		status int
		reply  string
	}{
		{"empty", false, 200, ""},
		{"malformed", false, 200, "{"},
		{"missing ok", false, 200, strings.Replace(sourceReply, `"ok":true,`, "", 1)},
		{"missing id", false, 200, strings.Replace(sourceReply, `"id":"a1",`, "", 1)},
		{"traversal", false, 200, strings.Replace(sourceReply, "a1", "..", 1)},
		{"slash", false, 200, strings.Replace(sourceReply, "a1", "a/b", 1)},
		{"escape", false, 200, strings.Replace(sourceReply, "a1", "%2f", 1)},
		{"query", false, 200, strings.Replace(sourceReply, "a1", "a?b", 1)},
		{"empty path", false, 200, strings.Replace(sourceReply, "/demo", "", 1)},
		{"relative", false, 200, strings.Replace(sourceReply, "/demo", "demo", 1)},
		{"redirect", false, 307, ""},
		{"lost open", false, 0, ""},
		{"wrong status", false, 503, sourceBusy},
		{"wrong code", false, 409, strings.Replace(sourceBusy, "store_busy", "broken", 1)},
		{"bad busy", false, 409, strings.Replace(sourceBusy, "false", "true", 1)},
		{"missing busy message", false, 409, `{"ok":false,"error":{"code":"store_busy"}}`},
		{"null busy message", false, 409, `{"ok":false,"error":{"code":"store_busy","message":null}}`},
		{"non-string busy message", false, 409, `{"ok":false,"error":{"code":"store_busy","message":42}}`},
		{"extra busy", false, 409, sourceBusy + "{}"},
		{"oversize busy", false, 409, sourceBusy + strings.Repeat(" ", maxErrorBody)},
		{"lost busy", false, 409, sourceBusy},
		{"lost check", true, 0, ""},
		{"busy check", true, 409, sourceBusy},
		{"redirect check", true, 307, ""},
		{"wrong id", true, 200, strings.Replace(sourceAck, "a1", "b", 1)},
		{"extra check", true, 200, sourceAck + "{}"},
		{"closed during check", true, 200, sourceAck},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls int
			var opening, reply operationBody
			var lease *WorkflowSourceLease
			client := operationClient(func(req *http.Request) (*http.Response, error) {
				calls++
				path, payload := "stores/workflow-source", `{"selector":"team/demo"}`
				if tc.check && calls == 2 {
					path += "/a1/check"
					payload = "{}"
				}
				raw, err := io.ReadAll(req.Body)
				if err != nil || string(raw) != payload || req.Method != "POST" ||
					req.URL.String() != "http://core"+modproto.APIPrefix+path || len(req.Header) != 2 ||
					req.Header.Get("Authorization") != "Bearer secret-token" || req.Header.Get("Content-Type") != "application/json" || calls > 2 {
					t.Fatal("unexpected request")
				}
				if tc.check && calls == 1 {
					opening.hold(req, sourceReply)
					return &http.Response{StatusCode: 200, Body: &opening}, nil
				}
				if tc.name == "closed during check" {
					lease.Close()
				}
				if tc.status == 0 {
					return nil, io.ErrUnexpectedEOF
				}
				reply.Reader = strings.NewReader(tc.reply)
				if tc.name == "lost busy" {
					reply.Reader = io.MultiReader(reply.Reader, iotest.ErrReader(io.ErrUnexpectedEOF))
				}
				return &http.Response{StatusCode: tc.status, Body: &reply, Header: http.Header{"Location": {"http://other/"}}}, nil
			})
			var err error
			lease, err = client.OpenWorkflowSource(t.Context(), "team/demo")
			want := 1
			if tc.check {
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Close()
				err = lease.Check(t.Context())
				want++
			}
			if err == nil || calls != want || tc.status != 0 && reply.closes != 1 {
				t.Fatalf("error %v, calls %d, closes %d", err, calls, reply.closes)
			}
			if (tc.status == 0 || tc.name == "lost busy") && !IsUnreachable(err) {
				t.Fatalf("want transport error, got %v", err)
			}
		})
	}
	for _, end := range []string{"EOF", "buffered data", "loss during check"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var body operationBody
				var writer *io.PipeWriter
				calls := 0
				client := operationClient(func(req *http.Request) (*http.Response, error) {
					calls++
					if calls > 1 {
						writer.Close()
						synctest.Wait()
						return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sourceAck))}, nil
					}
					prefix := sourceReply + "\n"
					if end == "buffered data" {
						prefix += "!"
					}
					writer = body.hold(req, prefix)
					if end == "EOF" {
						writer.Close()
					}
					return &http.Response{StatusCode: 200, Body: &body}, nil
				})
				lease, err := client.OpenWorkflowSource(t.Context(), "team/demo")
				if end == "buffered data" {
					if err == nil || lease != nil || body.closes != 1 {
						t.Fatal("opening exposed a lease with buffered trailing data or failed to close it")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Close()
				synctest.Wait()
				if err := lease.Check(t.Context()); err == nil || body.closes != 1 || end != "loss during check" && calls != 1 {
					t.Fatalf("error %v, calls %d, closes %d", err, calls, body.closes)
				}
			})
		})
	}
}
