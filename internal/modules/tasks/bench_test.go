package tasksmodule_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/version"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

// The benchmarks measure what serving the task routes from a module costs: the
// same task read called on the service in process, and through the operator
// API and the agent tools socket, each of which goes through the gateway and
// a real unix socket to the module's handler, as in the daemon.

// benchAgent is the responsible agent of the benchmark queue, so it may read
// the task.
const benchAgent = "runner"

// benchService returns a task service over a fresh store with one queue and
// one task, and the key of that task.
func benchService(b *testing.B) (*tasks.Service, string) {
	b.Helper()
	core := storetest.Open(b)
	if _, err := core.DB.Exec("INSERT INTO agents(name,image_ref,enabled) VALUES (?, 'basic:latest',1)", benchAgent); err != nil {
		b.Fatal(err)
	}
	private := taskstest.Open(b)
	svc := tasks.NewService(private.DB, "customer", nil)
	svc.SetReader(private.Reader())
	svc.SetAgentSource(storetest.AgentSource(core.Reader()))
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{
		Prefix: "BEN", Name: "Bench", ResponsibleAgent: benchAgent,
	}); err != nil {
		b.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{
		Queue: "BEN", Title: "Bench task", Description: "a task the benchmarks read",
	})
	if err != nil {
		b.Fatal(err)
	}
	return svc, task.Key
}

// benchGateway serves the tasks module over svc on a unix socket with
// modkit.Serve and returns a gateway that reaches it through that socket,
// with the module's routes active, and the registry the gateway fills.
func benchGateway(b *testing.B, svc *tasks.Service) (*gateway.Gateway, *dispatch.Registry) {
	b.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := tasksmodule.New(tasksmodule.Config{Version: version.Version, Control: svc, Log: log})
	dir := testutil.ShortDir(b)
	sock := filepath.Join(dir, "module.sock")
	ctx, cancel := context.WithCancel(context.Background())
	listening := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- modkit.Serve(ctx, m.Module, nil, modkit.ServeConfig{
			Name: tasksmodule.Name, Socket: sock, Workdir: filepath.Join(dir, "embedded"),
			OnListening: func() { close(listening) },
		})
	}()
	select {
	case <-listening:
	case err := <-done:
		cancel()
		b.Fatalf("module did not listen: %v", err)
	}
	b.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			b.Errorf("module serve: %v", err)
		}
	})

	manifest, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		b.Fatal(err)
	}
	manifest.State.OperatorDeadlines = bundled.TasksOperatorDeadlines()
	reg := dispatch.New()
	if err := reg.RegisterGroup("workflow", "Build and inspect workflow images"); err != nil {
		b.Fatal(err)
	}

	backend := gateway.NewSocketBackend(func(name string) (string, bool) {
		return sock, name == tasksmodule.Name
	})
	gw := gateway.New(reg, backend, func() string { return "user:customer" }, log, nil)
	if err := gw.Activate(manifest); err != nil {
		b.Fatal(err)
	}
	return gw, reg
}

// BenchmarkTaskGetDirect reads a task by calling the task service in process,
// as the operator (the baseline of BenchmarkTaskGetThroughGateway) and as the
// agent (the baseline of BenchmarkTaskToolThroughGateway): the service checks
// an agent's access with more work than an operator's.
func BenchmarkTaskGetDirect(b *testing.B) {
	svc, key := benchService(b)
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		actor tasks.Actor
	}{
		{"operator", tasks.CustomerActor("customer")},
		{"agent", tasks.AgentActor(benchAgent)},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				detail, err := svc.GetTask(ctx, c.actor, key)
				if err != nil || detail.Task.Key != key {
					b.Fatalf("get %s: %v", key, err)
				}
			}
		})
	}
}

// BenchmarkTaskGetThroughGateway reads the same task as an operator: GET
// /api/tasks/{key} through the API server's handler, the gateway, the unix
// socket and the module's command handler to the service.
func BenchmarkTaskGetThroughGateway(b *testing.B) {
	svc, key := benchService(b)
	gw, reg := benchGateway(b, svc)
	server := api.NewServer(reg, &dispatch.Ctx{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	server.SetGateway(gw)
	handler := server.Handler()
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks/"+key, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"key":"`+key+`"`) {
			b.Fatalf("GET /api/tasks/%s = %d %s", key, rec.Code, rec.Body)
		}
	}
}

// BenchmarkTaskToolThroughGateway reads the same task as an agent: POST
// /tools/tasks/show through the agent tools server's handler, the gateway's
// agent route, the unix socket and the module's tool handler to the service.
func BenchmarkTaskToolThroughGateway(b *testing.B) {
	svc, key := benchService(b)
	gw, _ := benchGateway(b, svc)
	tools := agentapi.NewServer(agentapi.Deps{
		Agent:        benchAgent,
		Capabilities: []string{"tasks"},
		ModuleRoute:  gw.ServeAgent(benchAgent, ""),
	})
	handler := tools.Handler()
	body := `{"key":"` + key + `"}`
	b.ReportAllocs()
	for b.Loop() {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/tools/tasks/show", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"key":"`+key+`"`) {
			b.Fatalf("POST /tools/tasks/show = %d %s", rec.Code, rec.Body)
		}
	}
}
