package tasksmodule_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func TestMetricsSnapshotOverModuleSocket(t *testing.T) {
	t.Parallel()
	st := taskstest.Open(t)
	svc := tasks.NewService(st.DB, "customer", nil)
	svc.SetReader(st.Reader())
	customer := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(t.Context(), customer, tasks.CreateQueueInput{Prefix: "DEV", Name: "Development"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(t.Context(), customer, tasks.CreateTaskInput{Queue: "DEV", Title: "Ship"})
	if err != nil {
		t.Fatal(err)
	}

	m := tasksmodule.New(tasksmodule.Config{Version: "1.0.0", Metrics: svc})
	g := startMetricsSnapshotSocket(t, m)
	client := taskproto.Services{Call: g.CallService}
	got, err := client.MetricsSnapshot(t.Context(), taskproto.MetricsSnapshotRequest{Key: task.Key})
	if err != nil || len(got.Tasks) != 1 || got.Tasks[0].Key != task.Key || got.Tasks[0].Title != "Ship" {
		t.Fatalf("socket metrics snapshot = %#v, %v", got, err)
	}
	snapshot := got.Tasks[0]
	if snapshot.Aliases == nil || snapshot.Visits == nil || got.Workflows == nil ||
		len(snapshot.Changes) != 1 || snapshot.Changes[0].Status != "open" {
		t.Fatalf("socket metrics snapshot lists = %#v, workflows %#v", snapshot, got.Workflows)
	}
	if routes := tasksmodule.New(tasksmodule.Config{Version: "1.0.0"}).FullManifest().API.ServiceRoutes; len(routes) != 0 {
		t.Errorf("service routes with no providers = %v", routes)
	}
}

func startMetricsSnapshotSocket(t *testing.T, m *tasksmodule.Module) *gateway.Gateway {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	sock := filepath.Join(testutil.ShortDir(t), "mod.sock")
	workdir := t.TempDir()
	listening := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- modkit.Serve(ctx, m.Module, nil, modkit.ServeConfig{
			Socket: sock, Workdir: workdir, OnListening: func() { close(listening) },
		})
	}()
	select {
	case <-listening:
	case err := <-done:
		t.Fatalf("modkit.Serve did not listen: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatalf("modkit.Serve did not listen: %v", <-done)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("modkit.Serve: %v", err)
		}
	})

	manifest, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	manifest.State.OperatorDeadlines = bundled.TasksOperatorDeadlines()
	reg := dispatch.New()
	if err := reg.RegisterGroup("workflow", "Build and inspect workflow images"); err != nil {
		t.Fatal(err)
	}
	g := gateway.New(reg, gateway.NewSocketBackend(func(name string) (string, bool) {
		return sock, name == tasksmodule.Name
	}), nil, nil, nil)
	if err := g.Activate(manifest); err != nil {
		t.Fatal(err)
	}
	return g
}
