package metrics

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	tasksmodule "github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
)

func BenchmarkTaskService(b *testing.B) {
	st := storetest.Open(b)
	private := taskstest.Open(b)
	svc := tasks.NewService(private.DB, "customer", nil)
	svc.SetReader(private.Reader())
	customer := tasks.CustomerActor("customer")
	if _, err := svc.CreateQueue(b.Context(), customer, tasks.CreateQueueInput{Prefix: "DEV", Name: "Development"}); err != nil {
		b.Fatal(err)
	}
	task, err := svc.CreateTask(b.Context(), customer, tasks.CreateTaskInput{Queue: "DEV", Title: "Ship"})
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	if _, err := st.DB.Exec(`INSERT INTO ai_requests(id, ts, agent, iteration, input_tokens, status, task_id)
		VALUES ('benchmark-ai', ?, 'alice', 'it-1', 42, 'ok', ?)`, store.FormatTime(now), task.Key); err != nil {
		b.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		provider taskproto.MetricsSnapshots
	}{
		{"local", svc},
		{"socket", benchmarkTaskSocket(b, svc)},
	} {
		b.Run(tt.name, func(b *testing.B) {
			db := openDB(b)
			reader := New(db, coreUsage(b, db, st.Reader()), tt.provider, func() time.Time { return now })
			b.ReportAllocs()
			for b.Loop() {
				if _, err := reader.Task(b.Context(), task.Key); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchmarkTaskSocket(b *testing.B, provider taskproto.MetricsSnapshots) taskproto.Services {
	b.Helper()
	m := tasksmodule.New(tasksmodule.Config{Version: "1.0.0", Metrics: provider})
	manifest, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		b.Fatal(err)
	}
	sock := filepath.Join(testutil.ShortDir(b), "metrics.sock")
	manifest.State.OperatorDeadlines = bundled.TasksOperatorDeadlines()
	reg := dispatch.New()
	if err := reg.RegisterGroup("workflow", "Build and inspect workflow images"); err != nil {
		b.Fatal(err)
	}
	g := gateway.New(reg, gateway.NewSocketBackend(func(name string) (string, bool) {
		return sock, name == tasksmodule.Name
	}), nil, nil, nil)
	if err := g.Activate(manifest); err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(b.Context())
	b.Cleanup(cancel)
	listening := make(chan struct{})
	done := make(chan error, 1)
	cfg := modkit.ServeConfig{Socket: sock, Workdir: b.TempDir(), OnListening: func() { close(listening) }}
	go func() { done <- modkit.Serve(ctx, m.Module, nil, cfg) }()
	select {
	case <-listening:
	case err := <-done:
		b.Fatalf("start Tasks module: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		b.Fatalf("Tasks module did not listen: %v", <-done)
	}
	b.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			b.Errorf("stop Tasks module: %v", err)
		}
	})
	return taskproto.Services{Call: g.CallService}
}
