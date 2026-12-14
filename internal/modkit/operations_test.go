package modkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

var (
	createBuild  = modproto.OperationCreateRequest{Kind: "workflow.build", Path: "/demo"}
	buildSuccess = modproto.OperationFinishRequest{WorkflowResult: &modproto.WorkflowImageBuildResult{
		Name: "demo", Version: "1", Digest: "abc", Tags: []string{},
	}}
	buildFailure = modproto.OperationFinishRequest{Failure: &modproto.OperationFailure{Code: "broken", Message: "bad build"}}
)

func TestOperationClientUnix(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"success", "failure", "revoke", "close", "cancel", "panic"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			st := &operations.Store{DB: storetest.Open(t).DB, Dir: t.TempDir()}
			runner := operations.NewRunner(t.Context(), st, nil, nil)
			t.Cleanup(runner.Shutdown)
			reg := plugins.NewTokenRegistry(nil)
			token, err := reg.Mint(plugins.Identity{Name: "builder", Bundled: true, Protocol: 2, Permissions: []string{modproto.PermOperationsWrite}})
			if err != nil {
				t.Fatal(err)
			}
			api := moduleapi.New(moduleapi.Config{Tokens: reg, Operations: runner})
			client := NewClient(serveUnix(t, api), token)
			module, cancel := context.WithCancel(t.Context())
			defer cancel()
			lease, err := client.OpenOperation(module, createBuild)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			op := lease.Started.Operation
			if op.ID <= 0 || op.Kind != createBuild.Kind || op.Status != operations.StatusRunning {
				t.Fatalf("opening reply = %+v", op)
			}
			lease.Started.Operation.ID++ // The public view must not redirect either write.
			var reply modproto.OperationStarted
			switch action {
			case "success", "failure":
				trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
					if info.Reused {
						t.Error("operation write reused a connection")
					}
				}}
				ctx := httptrace.WithClientTrace(module, trace)
				if err := lease.Append(ctx, "done 100%"); err != nil {
					t.Fatal(err)
				}
				select {
				case <-lease.Done():
					t.Fatal("lease released before finish")
				default:
				}
				req := buildSuccess
				if action == "failure" {
					req = buildFailure
				}
				reply, err = lease.Finish(ctx, req)
				if err != nil {
					t.Fatal(err)
				}
				rec, ok, err := st.Get(op.ID)
				if err != nil || !ok || !reflect.DeepEqual(operations.View(rec), reply.Operation) {
					t.Fatalf("stored = %+v, %v, %v, reply = %+v", rec, ok, err, reply)
				}
				log, err := st.ReadLog(op.ID, 0)
				if err != nil || !strings.Contains(log.Content, "done 100%") {
					t.Fatalf("log = %q, %v", log.Content, err)
				}
			case "revoke":
				reg.Revoke(token)
			case "close":
				if err := lease.Close(); err != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			case "panic":
				func() {
					defer func() {
						if recover() != "builder panic" {
							t.Fatal("missing builder panic")
						}
					}()
					defer lease.Close()
					panic("builder panic")
				}()
			}
			select {
			case <-lease.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("lease not released")
			}
			if reply.Operation.ID == 0 && !testutil.WaitFor(5*time.Second, func() bool {
				rec, ok, err := st.Get(op.ID)
				return err == nil && ok && rec.Status == operations.StatusFailed && rec.ErrorCode == "module_unavailable"
			}) {
				t.Fatal("disconnected build not marked failed")
			}
		})
	}
}

type operationTransport func(*http.Request) (*http.Response, error)

func (f operationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	return f(req)
}

func operationClient(f operationTransport) *Client {
	return &Client{http: &http.Client{Transport: f}, token: "secret-token"}
}

const (
	openReply   = `{"ok":true,"result":{"operation":{"id":7,"kind":"workflow.build","status":"running"}}}`
	finishReply = `{"ok":true,"result":{"operation":{"id":7,"kind":"workflow.build","status":"succeeded","workflow_result":{"name":"demo","version":"1","digest":"abc","tags":[],"created":false}}}}`
)

type operationBody struct {
	io.Reader
	closes int
}

func (b *operationBody) Close() error {
	b.closes++
	return nil
}

// Send the prefix in one read, then block like the Unix transport until cancellation or a peer close.
func (b *operationBody) hold(req *http.Request, prefix string) *io.PipeWriter {
	r, w := io.Pipe()
	context.AfterFunc(req.Context(), func() { w.CloseWithError(req.Context().Err()) })
	b.Reader = io.MultiReader(strings.NewReader(prefix), r)
	return w
}

func TestOperationClientDeadline(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{"headers", "partial", "append", "finish"} {
		t.Run(stage, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var body operationBody
				client := operationClient(func(req *http.Request) (*http.Response, error) {
					if stage == "headers" {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					body.hold(req, `{"ok":true,"result":`)
					return &http.Response{StatusCode: 200, Body: &body}, nil
				})
				start := time.Now()
				var err error
				if stage == "append" || stage == "finish" {
					lease := &OperationLease{client: client, id: 7}
					if stage == "append" {
						err = lease.Append(t.Context(), "a line")
					} else {
						_, err = lease.Finish(t.Context(), buildSuccess)
					}
				} else {
					_, err = client.OpenOperation(t.Context(), createBuild)
				}
				if !errors.Is(err, context.DeadlineExceeded) || !IsUnreachable(err) || time.Since(start) != 30*time.Second {
					t.Fatalf("error = %v after %v", err, time.Since(start))
				}
				if stage != "headers" && body.closes != 1 {
					t.Fatalf("body closed %d times", body.closes)
				}
			})
		})
	}
	t.Run("quiet lease ends before finish response", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			var body operationBody
			var stream *io.PipeWriter
			var lease *OperationLease
			client := operationClient(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == modproto.APIPrefix+"operations" {
					stream = body.hold(req, openReply+"\n")
					return &http.Response{StatusCode: 200, Body: &body}, nil
				}
				stream.Close()
				<-lease.Done()
				if err := req.Context().Err(); err != nil {
					t.Fatalf("lease EOF cancelled finish: %v", err)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(finishReply))}, nil
			})
			var err error
			lease, err = client.OpenOperation(t.Context(), createBuild)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			<-time.After(time.Hour)
			synctest.Wait()
			select {
			case <-lease.Done():
				t.Fatal("quiet lease expired")
			default:
			}
			reply, err := lease.Finish(t.Context(), buildSuccess)
			if err != nil || reply.Operation.Status != "succeeded" || body.closes != 1 {
				t.Fatalf("finish = %+v, %v, body closes = %d", reply, err, body.closes)
			}
		})
	})
}

func TestOperationClientProtocol(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, path, reply string
		status            int
	}{
		{"malformed", "", "{", 200},
		{"missing result", "", `{"ok":true}`, 200},
		{"missing ok", "", strings.Replace(openReply, `"ok":true,`, "", 1), 200},
		{"negative ok", "", strings.Replace(openReply, "true", "false", 1), 200},
		{"wrong kind", "", strings.Replace(openReply, "workflow", "image", 1), 200},
		{"invalid id", "", strings.Replace(openReply, "7", "-1", 1), 200},
		{"not running", "", finishReply, 200},
		{"wrong log id", "/7/log", `{"ok":true,"result":{"id":8}}`, 200},
		{"log trailing data", "/7/log", `{"ok":true,"result":{"id":7}}{}`, 200},
		{"wrong finish id", "/7/finish", strings.Replace(finishReply, "7", "8", 1), 200},
		{"wrong finish kind", "/7/finish", strings.Replace(finishReply, "workflow", "image", 1), 200},
		{"wrong stored result", "/7/finish", strings.Replace(finishReply, "abc", "xyz", 1), 200},
		{"not terminal", "/7/finish", openReply, 200},
		{"wrong failure status", "/7/finish", finishReply, 200},
		{"wrong success status", "/7/finish", strings.Replace(finishReply, "succeeded", "failed", 1), 200},
		{"redirect", "", "", 307},
		{"refused", "/7/log", `{"ok":false,"error":{"code":"forbidden","message":"no"}}`, 403},
		{"lost create", "", "", 0},
		{"lost log", "/7/log", "", 0},
		{"lost finish", "/7/finish", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls int
			body := &operationBody{Reader: strings.NewReader(tc.reply)}
			client := operationClient(func(req *http.Request) (*http.Response, error) {
				calls++
				payload, err := io.ReadAll(req.Body)
				if err != nil || strings.Contains(string(payload), "secret-token") || req.Method != "POST" ||
					req.URL.String() != "http://core"+modproto.APIPrefix+"operations"+tc.path ||
					len(req.Header) != 2 || req.Header.Get("Authorization") != "Bearer secret-token" ||
					req.Header.Get("Content-Type") != "application/json" {
					t.Fatal("unexpected method, target, headers or payload")
				}
				if tc.status == 0 {
					return nil, io.ErrUnexpectedEOF
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"http://other/"}}, Body: body}, nil
			})
			var err error
			lease := &OperationLease{client: client, id: 7, kind: createBuild.Kind}
			switch tc.path {
			case "":
				_, err = client.OpenOperation(t.Context(), createBuild)
			case "/7/log":
				err = lease.Append(t.Context(), "log")
			case "/7/finish":
				req := buildSuccess
				if tc.name == "wrong failure status" {
					req = buildFailure
				}
				_, err = lease.Finish(t.Context(), req)
			}
			if err == nil || calls != 1 || (tc.status != 0 && body.closes != 1) {
				t.Fatalf("error = %v, calls = %d, closes = %d", err, calls, body.closes)
			}
			if tc.status == 0 && !IsUnreachable(err) {
				t.Fatalf("expected transport error, got %v", err)
			}
			if tc.status >= 300 {
				var ce *CoreError
				if !errors.As(err, &ce) || ce.Status != tc.status || (tc.status == 403 && ce.Code != "forbidden") {
					t.Fatalf("expected core error, got %v", err)
				}
			}
		})
	}
	for _, end := range []string{"buffered data", "read error", "double close"} {
		t.Run(end, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				var body operationBody
				var stream *io.PipeWriter
				var ctx context.Context
				client := operationClient(func(req *http.Request) (*http.Response, error) {
					ctx = req.Context()
					prefix := openReply + "\n"
					if end == "buffered data" {
						prefix += "!"
					}
					stream = body.hold(req, prefix)
					return &http.Response{StatusCode: 200, Body: &body}, nil
				})
				lease, err := client.OpenOperation(t.Context(), createBuild)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				switch end {
				case "read error":
					stream.CloseWithError(io.ErrUnexpectedEOF)
				case "double close":
					for range 2 {
						if err := lease.Close(); err != nil {
							t.Fatal(err)
						}
					}
				}
				<-lease.Done()
				if ctx.Err() == nil || body.closes != 1 {
					t.Fatalf("request error = %v, body closes = %d", ctx.Err(), body.closes)
				}
			})
		})
	}
}
