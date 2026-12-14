package tasksmodule

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

func (f *workflowFixture) completed(t *testing.T, id int64) operations.Record {
	t.Helper()
	var rec operations.Record
	waitWorkflow(t, func() bool {
		var ok bool
		var err error
		rec, ok, err = f.ops.Get(id)
		return err == nil && ok && rec.Status != "running"
	})
	return rec
}

func TestWorkflowBuildLifecycle(t *testing.T) {
	t.Parallel()
	f := newWorkflowFixture(t, nil, nil)
	path := filepath.Join(t.TempDir(), "100%s")
	if err := os.Rename(f.dir, path); err != nil {
		t.Fatal(err)
	}
	p := map[string]any{"path": " " + path + " ", "initiator": "cli"}
	op := mustCall(t, f.Handler, "workflow.build", p)["operation"].(map[string]any)
	if op["status"] != "running" {
		t.Fatal(op)
	}
	rec := f.completed(t, 1)
	if rec.Title != "workflow build "+path || rec.Initiator != "cli" || len(rec.Params) != 1 || rec.Params["path"] != path || rec.Status != "succeeded" {
		t.Fatal(rec)
	}
	log, err := f.ops.ReadLog(1, 0)
	if err != nil || !strings.Contains(log.Content, "parse "+path) || !strings.Contains(log.Content, "validate and publish workflow flow 1.0.0") || !strings.Contains(log.Content, "published flow 1.0.0 digest ") {
		t.Fatal(log, err)
	}
	p["wait"] = true
	op = mustCall(t, f.Handler, "workflow.build", p)["operation"].(map[string]any)
	if op["status"] != "succeeded" || op["workflow_result"].(map[string]any)["created"] != false {
		t.Fatal(op)
	}
	log, err = f.ops.ReadLog(2, 0)
	if err != nil || !strings.Contains(log.Content, "flow 1.0.0 is already published with digest ") {
		t.Fatal(log, err)
	}
	writeFlow(t, path, strings.Replace(flowSource, "initial_status: work", "initial_status: gone", 1))
	e := workflowError(t, f.Handler, "build", p, 400, "workflow_invalid")
	rec = f.completed(t, 3)
	if rec.ErrorMessage != e["message"] || rec.ErrorCode != e["code"] {
		t.Fatal(rec, e)
	}
	log, err = f.ops.ReadLog(3, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range e["details"].(map[string]any)["errors"].([]any) {
		v := item.(map[string]any)
		if !strings.Contains(log.Content, fmt.Sprintf("invalid: %s %s: %s", v["code"], v["path"], v["message"])) {
			t.Fatal(log.Content, v)
		}
	}
	if op := mustCall(t, f.Handler, "workflow.build", map[string]any{"source": "broken"})["operation"].(map[string]any); op["status"] != "running" || f.completed(t, 4).ErrorCode != "bad_store" {
		t.Fatal(op)
	}
}

func startWorkflowBuild(t *testing.T, ctx context.Context, h http.Handler, milestone <-chan struct{}) <-chan *httptest.ResponseRecorder {
	t.Helper()
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequestWithContext(ctx, "POST", "/commands/workflow.build", strings.NewReader(waitingBuild))
		req.Header.Set(modproto.HeaderCaller, "operator")
		req.Header.Set(modproto.HeaderPrincipal, "user:customer")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		out <- rr
	}()
	select {
	case <-milestone:
	case rr := <-out:
		t.Fatalf("build returned before milestone: %d %s", rr.Code, rr.Body)
	case <-time.After(5 * time.Second):
		t.Fatal("build did not reach milestone")
	}
	return out
}

const waitingBuild = `{"params":{"wait":true,"source":"team/flow"}}`

func TestWorkflowBuildLifecycleDisconnect(t *testing.T) {
	t.Parallel()
	opened := make(chan struct{})
	hold, release := context.WithCancel(t.Context())
	defer release()
	f := newWorkflowFixture(t, nil, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/workflow-source") {
				close(opened)
				select {
				case <-hold.Done():
				case <-r.Context().Done():
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reply := startWorkflowBuild(t, ctx, f.Handler, opened)
	cancel()
	select {
	case <-reply:
	case <-time.After(5 * time.Second):
		t.Fatal("waiter did not leave")
	}
	release()
	rec := f.completed(t, 1)
	if rec.Status != "succeeded" || rec.Title != "workflow build team/flow" || len(rec.Params) != 1 || rec.Params["source"] != "team/flow" {
		t.Fatal(rec)
	}
}

func TestWorkflowBuildShutdown(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"panic", "append", "persist", "lost", "late", "source loss"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var finishes atomic.Int32
			var panicNow atomic.Bool
			clock := func() time.Time {
				if panicNow.Load() {
					panic("deliberate")
				}
				return time.Now()
			}
			ended, sourceClosed := make(chan struct{}), make(chan struct{})
			sourceCtx, drop := context.WithCancel(t.Context())
			defer drop()
			f := newWorkflowFixture(t, clock, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case strings.HasSuffix(r.URL.Path, "/operations"):
						defer close(ended)
					case strings.HasSuffix(r.URL.Path, "/workflow-source"):
						defer close(sourceClosed)
						ctx, cancel := context.WithCancel(r.Context())
						defer cancel()
						stop := context.AfterFunc(sourceCtx, cancel)
						defer stop()
						r = r.WithContext(ctx)
					case strings.HasSuffix(r.URL.Path, "/check") && mode == "source loss":
						drop()
						<-sourceClosed
					case strings.HasSuffix(r.URL.Path, "/log") && mode == "append":
						modkit.WriteError(w, modkit.Error{Status: 500, Code: "internal", Msg: "private append failure"})
						return
					case strings.HasSuffix(r.URL.Path, "/finish"):
						finishes.Add(1)
						if mode == "lost" || mode == "late" {
							rr := httptest.NewRecorder()
							next.ServeHTTP(rr, r)
							<-ended
							if mode == "late" {
								_, _ = w.Write(rr.Body.Bytes())
							}
							return
						}
					}
					next.ServeHTTP(w, r)
				})
			})
			panicNow.Store(mode == "panic")
			if mode == "persist" {
				if _, err := f.ops.DB.Exec("CREATE TRIGGER refuse_finish BEFORE UPDATE ON operations BEGIN SELECT RAISE(ABORT,'no finish'); END"); err != nil {
					t.Fatal(err)
				}
			}
			code, out := call(t, f.Handler, "user:customer", "workflow.build", map[string]any{"source": "team/flow", "wait": true})
			f.StopWorkflowImages()
			if mode == "late" {
				if code != 200 {
					t.Fatal(out)
				}
			} else if code != 500 || out["error"].(map[string]any)["message"] != internalErrorMsg {
				t.Fatal(code, out)
			}
			for _, ch := range []chan struct{}{ended, sourceClosed} {
				select {
				case <-ch:
				case <-time.After(5 * time.Second):
					t.Fatal("lease still open")
				}
			}
			if finishes.Load() != 1 {
				t.Fatal(finishes.Load())
			}
			rec, _, err := f.ops.Get(1)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "panic" && rec.ErrorCode != "internal" || mode == "append" && rec.ErrorCode != "build_failed" || mode == "lost" && rec.Status != "succeeded" || mode == "persist" && rec.Status != "running" {
				t.Fatal(rec)
			}
			if mode == "source loss" || mode == "panic" || mode == "append" {
				if rows, err := f.cfg.WorkflowImages.List(); err != nil || len(rows) != 0 {
					t.Fatal(rows, err)
				}
			}
		})
	}
	t.Run("stop waiting for source", func(t *testing.T) {
		t.Parallel()
		entered := make(chan struct{})
		f := newWorkflowFixture(t, nil, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/workflow-source") {
					_, _ = io.Copy(io.Discard, r.Body)
					close(entered)
					<-r.Context().Done()
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		reply := startWorkflowBuild(t, t.Context(), f.Handler, entered)
		var group sync.WaitGroup
		for range 8 {
			group.Go(func() { call(t, f.Handler, "user:customer", "workflow.build", map[string]any{"path": f.dir}) })
		}
		f.StopWorkflowImages()
		group.Wait()
		if (<-reply).Code == 200 {
			t.Fatal("cancelled job succeeded")
		}
		workflowError(t, f.Handler, "build", map[string]any{"path": f.dir}, 503, "module_unavailable")
	})
}

func TestWorkflowBuildShutdownDrainsHandlers(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"import", "remove"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			f := newWorkflowFixture(t, nil, nil)
			f.build(t)
			path, body := "/commands/workflow.rm", `{"params":{"name":"flow","tag":"latest"}}`
			if method == "remove" {
				mustCall(t, f.Handler, "workflow.rm", map[string]any{"name": "flow", "tag": "1.0.0"})
			} else {
				path = "/api/workflow-image-imports"
				body = workflowExport(f.Handler, "latest").Body.String()
			}
			conn, err := f.private.DB.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			before := f.private.DB.Stats().WaitCount
			// Lose the listener while the accepted request is still using the
			// private writer. The module parent remains live, just as on server loss.
			server := httptest.NewUnstartedServer(f.Handler)
			defer server.Close()
			stopped := make(chan struct{})
			go func() {
				_ = server.Config.Serve(server.Listener)
				f.StopWorkflowImages()
				close(stopped)
			}()
			reply := make(chan error, 1)
			go func() {
				req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+server.Listener.Addr().String()+path, strings.NewReader(body))
				if err == nil {
					req.Header.Set(modproto.HeaderCaller, "operator")
					req.Header.Set(modproto.HeaderPrincipal, "user:customer")
					var resp *http.Response
					resp, err = http.DefaultClient.Do(req)
					if err == nil {
						resp.Body.Close()
						if resp.StatusCode != 200 {
							err = fmt.Errorf("response: %s", resp.Status)
						}
					}
				}
				reply <- err
			}()
			waitWorkflow(t, func() bool { return f.private.DB.Stats().WaitCount > before })
			if err := server.Listener.Close(); err != nil {
				t.Fatal(err)
			}
			waitWorkflow(t, func() bool { return f.workflowCtx.Err() != nil })
			select {
			case <-stopped:
				t.Fatal("returned before DB use ended")
			default:
			}
			conn.Close()
			if err := <-reply; err != nil {
				t.Fatal(err)
			}
			<-stopped
		})
	}
}

func TestWorkflowBuildShutdownRevoke(t *testing.T) {
	t.Parallel()
	entered, released := make(chan struct{}), make(chan struct{})
	f := newWorkflowFixture(t, nil, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/workflow-source") {
				_, _ = io.Copy(io.Discard, r.Body)
				close(entered)
				<-r.Context().Done()
				close(released)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	reply := startWorkflowBuild(t, t.Context(), f.Handler, entered)
	f.revoke()
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("source acquisition survived operation lease loss")
	}
	if rr := <-reply; rr.Code != 500 || !strings.Contains(rr.Body.String(), internalErrorMsg) {
		t.Fatal(rr.Body)
	}
	if rec := f.completed(t, 1); rec.ErrorCode != "module_unavailable" {
		t.Fatal(rec)
	}
}

func TestWorkflowBuildFollowsWithOperationLifetime(t *testing.T) {
	t.Parallel()
	f := newWorkflowFixture(t, nil, nil)
	f.build(t)
	f.bindQueue(t)
	writeFlow(t, f.dir, strings.Replace(flowSource, "1.0.0", "1.1.0", 1))
	entered := make(chan struct{})
	release := make(chan struct{})
	f.cfg.Control.(*tasks.Service).SetGlobalEnv(func(ctx context.Context) ([]string, error) {
		close(entered)
		select {
		case <-ctx.Done():
			t.Error("waiter canceled the operation")
		case <-release:
			if ctx.Err() != nil || ctx.Done() == nil {
				t.Error("tag follow lost the operation lifetime")
			}
		case <-time.After(5 * time.Second):
			t.Error("build stuck after disconnect")
		}
		return nil, ctx.Err()
	})
	waiter, cancel := context.WithCancel(t.Context())
	defer cancel()
	reply := startWorkflowBuild(t, waiter, f.Handler, entered)
	cancel()
	select {
	case <-reply:
	case <-time.After(3 * time.Second):
		t.Error("waiter did not leave")
	}
	close(release)
	if rec := f.completed(t, 2); rec.Status != "succeeded" {
		t.Fatal("build failed after waiter left")
	}
	if got, err := f.cfg.Control.GetQueueWorkflow(t.Context(), tasks.CustomerActor("customer"), "DEV"); err != nil || got.Version != "1.1.0" {
		t.Errorf("binding after disconnect = %s, %v", got.Version, err)
	}
}

func TestWorkflowImportFollowsWithRequestContext(t *testing.T) {
	t.Parallel()
	f := newWorkflowFixture(t, nil, nil)
	f.build(t)
	f.bindQueue(t)
	other := newWorkflowFixture(t, nil, nil)
	writeFlow(t, other.dir, strings.Replace(flowSource, "1.0.0", "1.1.0", 1))
	other.build(t)
	var archive bytes.Buffer
	if _, err := other.cfg.WorkflowImages.Export(&archive, "flow", "latest"); err != nil {
		t.Fatal(err)
	}
	request, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	calls := 0
	f.cfg.Control.(*tasks.Service).SetGlobalEnv(func(ctx context.Context) ([]string, error) {
		calls++
		if calls == 1 {
			cancel()
			if ctx.Err() == nil {
				t.Error("import did not cancel its tag follow")
			}
			return nil, ctx.Err()
		}
		return nil, nil
	})
	// Cancellation leaves the publication intact. A duplicate retries the follow.
	for i, ctx := range []context.Context{request, t.Context()} {
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/workflow-image-imports", bytes.NewReader(archive.Bytes()))
		if err := f.workflowImport(httptest.NewRecorder(), req); err != nil {
			t.Fatal(err)
		}
		got, err := f.cfg.Control.GetQueueWorkflow(t.Context(), tasks.CustomerActor("customer"), "DEV")
		if err != nil || got.Revision != int64(i+1) || calls != i+1 {
			t.Fatalf("import %d: revision %d, lookups %d, err %v", i, got.Revision, calls, err)
		}
	}
}
