package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/store"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func workflowSourceDir(t *testing.T, version string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "workflows", "flow")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const source = `schema_version: 1
name: flow
workflow_version: %s
initial_status: work
statuses:
  - id: work
    owner: customer
    transitions: [{ on: done, to: finished }]
  - { id: finished, terminal: true }
`
	if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), fmt.Appendf(nil, source, version), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func workflowRequest(t *testing.T, socket, method, path, body string) string {
	t.Helper()
	status, raw := unixCall(t, socket, method, path, body)
	if status != 200 {
		t.Fatalf("%s %s: %d %s", method, path, status, raw)
	}
	return raw
}

func workflowBuildReply(t *testing.T, sock, body string) modproto.Operation {
	t.Helper()
	raw := workflowRequest(t, sock, "POST", "/api/workflow-images/build", body)
	var reply struct{ Result modproto.OperationStarted }
	if err := json.Unmarshal([]byte(raw), &reply); err != nil || reply.Result.Operation.ID == 0 {
		t.Fatal(raw, err)
	}
	return reply.Result.Operation
}

func registerWorkflowStore(t *testing.T, sock string) {
	t.Helper()
	dir := workflowSourceDir(t, "1.1.0")
	workflowRequest(t, sock, "POST", "/api/stores", fmt.Sprintf(`{"name":"team","source":%q}`, filepath.Dir(filepath.Dir(dir))))
}

func workflowDaemon(t *testing.T, withStores bool) *moduleDaemon {
	t.Helper()
	bins := tasksModuleBinaries(t)
	if withStores {
		bins = t.TempDir()
		installStoresBinary(t, bins)
		linkTasksBinaries(t, tasksModuleBinaries(t), bins)
	}
	d := startTasksAtReady(t, newModuleBase(t), bins, Options{runtimeDir: testutil.ShortDir(t)})
	waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, `"queues"`)
	if withStores {
		waitAnswer(t, d.p.Socket(), "GET", "/api/stores", 200, "[]")
	}
	sock := d.p.Socket()
	dir := workflowSourceDir(t, "1.0.0")
	op := workflowBuildReply(t, sock, fmt.Sprintf(`{"path":%q}`, dir))
	if op.Status != "running" {
		t.Fatal(op)
	}
	path := fmt.Sprintf("/api/operations/%d", op.ID)
	waitAnswer(t, sock, "GET", path, 200, `"status":"succeeded"`)
	waitAnswer(t, sock, "GET", path+"/log", 200, "validate and publish workflow flow 1.0.0")
	workflowRequest(t, sock, "POST", "/api/task-queues", `{"prefix":"DEV","name":"Dev"}`)
	workflowRequest(t, sock, "PUT", "/api/task-queues/DEV/workflow", `{"ref":"flow:latest"}`)
	return d
}

func workflowExportBytes(t *testing.T, sock string) []byte {
	t.Helper()
	cl := unixClient(sock)
	defer cl.CloseIdleConnections()
	res, err := cl.Get("http://unix/api/workflow-images/flow/latest/export")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/gzip" || res.Header.Get("Content-Disposition") != `attachment; filename="tariboy-workflow-image.tar.gz"` {
		t.Fatal(res.Status, res.Header, err)
	}
	return raw
}

func TestWorkflowImageGateway(t *testing.T) {
	source := workflowDaemon(t, true)
	src := source.p.Socket()
	registerWorkflowStore(t, src)
	op := workflowBuildReply(t, src, `{"source":"team/flow","wait":true,"initiator":"compose"}`)
	if op.Status != "succeeded" || op.WorkflowResult == nil || op.WorkflowResult.Version != "1.1.0" || op.Initiator != "compose" {
		t.Fatal(op)
	}
	raw := workflowExportBytes(t, src)
	checkBinding := func(sock string) {
		t.Helper()
		binding := workflowRequest(t, sock, "GET", "/api/task-queues/DEV/workflow", "")
		if !strings.Contains(binding, op.WorkflowResult.Digest) || !strings.Contains(binding, `"version":"1.1.0"`) {
			t.Fatal(binding)
		}
	}
	checkBinding(src)
	source.stop()
	dst := workflowDaemon(t, false).p.Socket()
	for _, want := range []string{`"created":true`, `"created":false`} {
		reply := workflowRequest(t, dst, "POST", "/api/workflow-image-imports", string(raw))
		if !strings.Contains(reply, want) || !strings.Contains(reply, op.WorkflowResult.Digest) {
			t.Fatal(reply)
		}
	}
	if !bytes.Equal(raw, workflowExportBytes(t, dst)) {
		t.Fatal("archive changed across gateways")
	}
	checkBinding(dst)
	cl := unixClient(dst)
	defer cl.CloseIdleConnections()
	res, err := cl.Post("http://unix/api/workflow-image-imports", "application/gzip", io.NopCloser(bytes.NewReader(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatal(res.Status)
	}
}

// Sequential because the Tasks fixture changes the daemon environment.
func TestWorkflowBuildShutdownWithStoreLocked(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p, client, _, wait := startOperationDaemon(t, ctx, Options{exeDir: tasksModuleBinaries(t)}, true)
	registerWorkflowStore(t, p.Socket())
	source, err := client.OpenWorkflowSource(t.Context(), "team/flow")
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	op := workflowBuildReply(t, p.Socket(), `{"source":"team/flow"}`)
	if op.Status != "running" {
		t.Fatal(op)
	}
	// The operation exists, but the worker may still be approaching the catalog wait.
	cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- wait() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Store contention blocked shutdown")
	}
	st, err := store.Open(p.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ops := operations.Store{DB: st.DB}
	record, ok, err := ops.Get(op.ID)
	if err != nil || !ok || record.Status != operations.StatusInterrupted || record.FinishedAt == "" {
		t.Fatal(record, ok, err)
	}
}

// Hold the module's response past the ordinary gateway timeout. Both ends
// use Unix sockets so the reverse proxy must propagate client cancellation.
func TestWorkflowArchiveGatewayGuard(t *testing.T) {
	t.Parallel()
	const export = "/api/workflow-images/flow/latest/export"
	const upload = "/api/workflow-image-imports"
	const timeout = 20 * time.Millisecond
	sock := filepath.Join(testutil.ShortDir(t), "tasks.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	staging := make(chan struct{})
	canceled := make(chan struct{})
	module := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Query().Has("token") || r.Header.Get(modproto.HeaderPrincipal) != "user:customer" {
			t.Errorf("credentials crossed the gateway: %s %v", r.URL, r.Header)
		}
		if r.URL.Query().Has("cancel") {
			close(staging)
			<-r.Context().Done()
			close(canceled)
			return
		}
		select {
		case <-time.After(3 * timeout):
		case <-r.Context().Done():
			return
		}
		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "archive" {
				t.Errorf("upload: %q, %v", body, err)
			}
		}
		_, _ = w.Write([]byte("ok"))
	})}
	go func() { _ = module.Serve(listener) }()
	t.Cleanup(func() { _ = module.Close() })
	manifest, err := modulehost.ManifestOf(tasksmodule.ProcessManifest(version.Version))
	if err != nil {
		t.Fatal(err)
	}
	manifest.State.OperatorDeadlines = bundled.TasksOperatorDeadlines()
	reg := commands.BuildRegistry()
	server := api.NewServer(reg, &dispatch.Ctx{Log: slog.Default()})
	gw := gateway.New(reg, gateway.NewSocketBackend(func(name string) (string, bool) { return sock, name == tasksmodule.Name }), func() string { return "user:customer" }, nil, server.RouteTaken)
	gw.CommandTimeout = timeout
	if err := gw.Activate(manifest); err != nil {
		t.Fatal(err)
	}
	server.SetGateway(gw)
	guarded := api.AuthMiddleware("secret", gw.StreamRoute, server.Handler())
	operatorSocket := filepath.Join(testutil.ShortDir(t), "operator.sock")
	ln, err := net.Listen("unix", operatorSocket)
	if err != nil {
		t.Fatal(err)
	}
	operator := &http.Server{Handler: guarded}
	go func() { _ = operator.Serve(ln) }()
	defer operator.Close()
	client := unixClient(operatorSocket)
	defer client.CloseIdleConnections()
	request := func(method, path string, body io.Reader) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, "http://unix"+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("Cookie", "secret")
		req.Header.Set(modproto.HeaderPrincipal, "user:fake")
		return req
	}
	check := func(req *http.Request, status int, want string) {
		t.Helper()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || !bytes.Contains(body, []byte(want)) {
			t.Fatalf("%s %s: %d %s %v", req.Method, req.URL, resp.StatusCode, body, err)
		}
	}
	type route struct{ method, path string }
	archives := []route{{"GET", export}, {"POST", upload}}
	for _, route := range archives {
		req := request(route.method, route.path+"?token=secret", nil)
		req.Header.Del("Authorization")
		check(req, 401, "unauthorized")
	}
	check(request("GET", export+"?token=secret", nil), 200, "ok")
	reader, writer := io.Pipe()
	defer writer.Close()
	req := request("POST", upload+"?token=secret", reader)
	req.ContentLength = 7
	go func() {
		defer writer.Close()
		_, _ = io.WriteString(writer, "arch")
		select {
		case <-time.After(3 * timeout):
			_, _ = io.WriteString(writer, "ive")
		case <-t.Context().Done():
		}
	}()
	check(req, 200, "ok")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req = request("GET", export+"?cancel=true", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	select {
	case <-staging:
	case <-time.After(5 * time.Second):
		t.Fatal("export never started")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("export still running")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled operator request did not return")
	}
	if err := module.Close(); err != nil {
		t.Fatal(err)
	}
	routes := append(archives,
		route{"GET", "/api/workflow-images"},
		route{"GET", "/api/workflow-images/flow/latest"},
		route{"DELETE", "/api/workflow-images/flow/latest"},
		route{"POST", "/api/workflow-images/build"},
		route{"POST", "/api/workflow-images/validate"})
	for _, route := range routes {
		check(request(route.method, route.path, nil), 503, "module_unavailable")
	}
}
