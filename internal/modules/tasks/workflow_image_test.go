package tasksmodule

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/operations"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/stores"
	"github.com/alekzonder/tariboy/internal/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
)

const flowSource = `schema_version: 1
name: flow
workflow_version: 1.0.0
initial_status: work
statuses:
  - id: work
    owner: customer
    transitions: [{ on: done, to: finished }]
  - { id: finished, terminal: true }
`

type workflowFixture struct {
	*Module
	http.Handler
	dir     string
	ops     *operations.Store
	catalog *stores.Catalog
	revoke  func()
}

func workflowHandler(m *Module) http.Handler {
	m.Commands = append(m.Commands, m.workflowCommands()...)
	m.Routes = m.workflowArchiveRoutes
	return m.Handler()
}

func newWorkflowFixture(t *testing.T, clock func() time.Time, intercept func(http.Handler) http.Handler) *workflowFixture {
	t.Helper()
	base, root := t.TempDir(), t.TempDir()
	dir := filepath.Join(root, "workflows", "flow")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeFlow(t, dir, flowSource)
	st := storetest.Open(t)
	svc := tasks.NewService(st.DB, "customer", clock)
	svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	images := svc.OpenWorkflowImages(t.Context(), filepath.Join(base, "workflows"))
	t.Cleanup(func() {
		_ = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				_ = os.Chmod(p, 0700)
			}
			return nil
		})
	})
	catalog := stores.New(st, base)
	if _, err := catalog.Add(t.Context(), "team", root, ""); err != nil {
		t.Fatal(err)
	}
	ops := &operations.Store{DB: st.DB, Dir: filepath.Join(base, "operations")}
	runner := operations.NewRunner(t.Context(), ops, nil, nil)
	t.Cleanup(runner.Shutdown)
	cfg := moduleapi.Config{Stores: catalog, Operations: runner, Tokens: plugins.NewTokenRegistry(nil)}
	id := moduleapitest.TasksIdentity()
	id.Permissions = append(id.Permissions, modproto.PermOperationsWrite, modproto.PermStoresWorkflowsRead)
	var client *modkit.Client
	var revoke func()
	if intercept == nil {
		client = moduleapitest.NewClient(t, cfg, id)
	} else {
		token, err := cfg.Tokens.Mint(id)
		if err != nil {
			t.Fatal(err)
		}
		revoke = func() { cfg.Tokens.Revoke(token) }
		api := moduleapi.New(cfg)
		client = moduleapitest.Serve(t, intercept(api), token)
		t.Cleanup(api.StopOperations)
	}
	m := New(Config{WorkflowImages: images, BaseDir: base, Control: svc})
	m.BindWorkflowImages(t.Context(), client)
	t.Cleanup(m.StopWorkflowImages)
	return &workflowFixture{m, workflowHandler(m), dir, ops, catalog, revoke}
}

func writeFlow(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func workflowError(t *testing.T, h http.Handler, cmd string, p map[string]any, status int, code string) map[string]any {
	t.Helper()
	got, out := call(t, h, "user:customer", "workflow."+cmd, p)
	e, _ := out["error"].(map[string]any)
	if got != status || e["code"] != code {
		t.Fatalf("%s = %d %v, want %d %s", cmd, got, out, status, code)
	}
	return e
}

func (f *workflowFixture) build(t *testing.T) map[string]any {
	t.Helper()
	op := mustCall(t, f.Handler, "workflow.build", map[string]any{"source": " team/flow ", "wait": true})["operation"].(map[string]any)
	if op["status"] != "succeeded" {
		t.Fatal(op)
	}
	return op["workflow_result"].(map[string]any)
}

func (f *workflowFixture) bindQueue(t *testing.T) {
	t.Helper()
	mustCall(t, f.Handler, "tasks.queue.create", map[string]any{"prefix": "DEV", "name": "Dev"})
	if _, err := f.cfg.Control.SetQueueWorkflow(t.Context(), tasks.CustomerActor("customer"), "DEV", "flow:latest", 0); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowCommands(t *testing.T) {
	t.Parallel()
	h := workflowHandler(New(Config{}))
	for _, cmd := range []string{"validate", "build", "ls", "inspect", "rm"} {
		workflowError(t, h, cmd, map[string]any{"path": "x"}, 503, "module_unavailable")
	}
	f := newWorkflowFixture(t, nil, nil)
	for _, cmd := range []string{"validate", "build"} {
		workflowError(t, f.Handler, cmd, map[string]any{"path": " ", "source": " "}, 400, "missing_path")
		workflowError(t, f.Handler, cmd, map[string]any{"path": " a ", "source": " b "}, 400, "bad_source")
	}
	if _, n, err := f.ops.List(1, 10); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	workflowError(t, f.Handler, "build", map[string]any{"source": "bad", "wait": true}, 400, "bad_store")
	if rec, ok, err := f.ops.Get(1); err != nil || !ok || rec.ErrorCode != "bad_store" {
		t.Fatal(rec, err)
	}
	workflowError(t, f.Handler, "validate", map[string]any{"source": "missing/test"}, 404, "store_not_found")
	p := map[string]any{"path": " " + f.dir + " ", "wait": true}
	writeFlow(t, f.dir, "[")
	for _, cmd := range []string{"validate", "build"} {
		workflowError(t, f.Handler, cmd, p, 400, "workflow_invalid")
	}
	writeFlow(t, f.dir, strings.Replace(flowSource, "initial_status: work", "initial_status: missing", 1))
	if v := mustCall(t, f.Handler, "workflow.validate", p); v["valid"] != false || len(v["errors"].([]any)) == 0 {
		t.Fatal(v)
	}
	writeFlow(t, f.dir, flowSource)
	v := mustCall(t, f.Handler, "workflow.validate", map[string]any{"source": " team/flow "})
	if v["valid"] != true || v["name"] != "flow" || v["version"] != "1.0.0" {
		t.Fatal(v)
	}
	for _, key := range []string{"pools", "files", "errors"} {
		if len(v[key].([]any)) != 0 {
			t.Fatal(v)
		}
	}
	if l := mustCall(t, f.Handler, "workflow.ls", nil); len(l["workflows"].([]any)) != 0 {
		t.Fatal(l)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "ROLE.md"), []byte("My role"), 0600); err != nil {
		t.Fatal(err)
	}
	first := f.build(t)
	if first["created"] != true || f.build(t)["created"] != false {
		t.Fatal(first)
	}
	if l := mustCall(t, f.Handler, "workflow.ls", nil); len(l["workflows"].([]any)) != 2 {
		t.Fatal(l)
	}
	for _, tag := range []any{"", "1.0.0", first["digest"]} {
		got := mustCall(t, f.Handler, "workflow.inspect", map[string]any{"name": "flow", "tag": tag})
		if got["digest"] != first["digest"] || got["role"].(map[string]any)["text"] != "My role" {
			t.Fatal(got)
		}
	}
	writeFlow(t, f.dir, flowSource+"\n")
	workflowError(t, f.Handler, "build", p, 409, "workflow_version_published")
	f.bindQueue(t)
	rm := map[string]any{"name": "flow", "tag": "1.0.0"}
	if mustCall(t, f.Handler, "workflow.rm", rm)["content_removed"] != false {
		t.Fatal("removed content early")
	}
	rm["tag"] = "latest"
	workflowError(t, f.Handler, "rm", rm, 409, "workflow_in_use")
	if err := f.cfg.Control.ClearQueueWorkflow(context.Background(), tasks.CustomerActor("customer"), "DEV", 1); err != nil {
		t.Fatal(err)
	}
	if mustCall(t, f.Handler, "workflow.rm", rm)["content_removed"] != true {
		t.Fatal("last tag retained")
	}
	workflowError(t, f.Handler, "inspect", rm, 404, "not_found")
}

func waitWorkflow(t *testing.T, cond func() bool) {
	t.Helper()
	if !testutil.WaitFor(5*time.Second, cond) {
		t.Fatal("workflow did not reach expected state")
	}
}

func TestWorkflowCommandsStoreLease(t *testing.T) {
	t.Parallel()
	t.Run("validation confirmation", func(t *testing.T) {
		t.Parallel()
		f := newWorkflowFixture(t, nil, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/check") {
					modkit.WriteError(w, modkit.Error{Status: 404, Code: "not_found", Msg: "lease lost"})
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		workflowError(t, f.Handler, "validate", map[string]any{"source": "team/flow"}, 500, "internal")
	})
	t.Run("hold through tag lookup", func(t *testing.T) {
		t.Parallel()
		finalLog, release := make(chan struct{}), make(chan struct{})
		f := newWorkflowFixture(t, nil, func(next http.Handler) http.Handler {
			var lines atomic.Int32
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/log") && lines.Add(1) == 3 {
					close(finalLog)
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				next.ServeHTTP(w, r)
			})
		})
		reply := workflowRequest(t.Context(), f.Handler, "POST", "/commands/workflow.build", waitingBuild)
		<-finalLog
		refreshed := make(chan error, 1)
		go func() { _, err := f.catalog.Refresh(t.Context(), "team"); refreshed <- err }()
		_, unlock, err := f.catalog.PrepareWorkflowBuildContext(t.Context(), "team/flow", 20*time.Millisecond)
		if err == nil {
			unlock()
		}
		close(release)
		if err != stores.ErrCatalogBusy {
			t.Fatalf("catalog available before publication log: %v", err)
		}
		if rr := <-reply; rr.Code != 200 {
			t.Fatal(rr.Body)
		}
		if err := <-refreshed; err != nil {
			t.Fatal(err)
		}
	})
}
