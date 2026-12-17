package moduleapi

import (
	"net"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func readSocket(t *testing.T, handler http.Handler) string {
	t.Helper()
	sock := filepath.Join(testutil.ShortDir(t), "api.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestServiceClientUnix(t *testing.T) {
	t.Parallel()
	db := taskstest.Open(t)
	_, err := db.DB.Exec(`INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES ('DEV','Development','','');
		INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, assignee, created_at, updated_at)
		VALUES (9007199254740993,'DEV-one','DEV','Current','open','user:customer','user:customer','agent:dev','','')`)
	if err != nil {
		t.Fatal(err)
	}
	svc := tasks.NewService(db.DB, "customer", nil)
	svc.SetReader(db.Reader())
	handler := tasksmodule.New(tasksmodule.Config{Version: "1", Metrics: svc, Assessment: svc, Titles: svc}).Handler()
	var calls atomic.Int32
	target := readSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get(modproto.HeaderCaller) != "module:reports" || r.Header.Get("Authorization") != "" {
			t.Error("wrong module caller or forwarded token")
		}
		handler.ServeHTTP(w, r)
	}))
	backend := gateway.NewSocketBackend(func(name string) (string, bool) { return target, name == "tasks" })
	gw := gateway.New(dispatch.New(), backend, func() string { return "user:customer" }, nil, nil)
	// Register the shipped service list, including startup.status, without operator routes.
	manifest := tasksmodule.ProcessManifest("1")
	m := modulehost.Manifest{Name: "tasks", ProtocolVersion: 2, Version: "1"}
	m.API.ServiceRoutes = manifest.API.ServiceRoutes
	if err := gw.Activate(m); err != nil {
		t.Fatal(err)
	}
	reg := modulehost.NewTokenRegistry(nil)
	token := readToken(t, reg, "modules.call:tasks")
	core := readSocket(t, New(Config{Tokens: reg, CallModuleService: gw.CallModuleService, Log: quiet()}))
	services := taskproto.Services{Call: modkit.NewClient(core, token).CallService}
	ctx := t.Context()
	subject, err := services.AssessmentSubject(ctx, taskproto.AssessmentSubjectRequest{TaskKey: "DEV-one", Agent: "dev"})
	if err != nil || !subject.Found || !subject.Linked || subject.TaskKey != "DEV-one" {
		t.Fatalf("subject=%+v err=%v", subject, err)
	}
	snapshot, err := services.MetricsSnapshot(ctx, taskproto.MetricsSnapshotRequest{Key: subject.TaskKey})
	if err != nil || len(snapshot.Tasks) != 1 || snapshot.Tasks[0].ID != 9007199254740993 || snapshot.Workflows == nil {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	if _, err := services.StartupStatus(ctx); !modproto.IsModuleUnavailable(err) {
		t.Errorf("startup.status: %v", err)
	}
	if _, err := services.TaskTitles(ctx, taskproto.TaskTitlesRequest{}); !modproto.IsModuleUnavailable(err) {
		t.Errorf("task.titles: %v", err)
	}
	if n := calls.Load(); n != 2 {
		t.Fatalf("got %d provider calls, want only the two shared services", n)
	}
}

func TestIterationProjectionClientUnix(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	reg := modulehost.NewTokenRegistry(nil)
	token := readToken(t, reg, "iterations.images", "ai.usage")
	core := readSocket(t, New(Config{Tokens: reg, Reader: st.Reader(), Log: quiet()}))
	client := modkit.NewClient(core, token)
	images, err := client.IterationImages(t.Context(), modproto.IterationImagesRequest{IDs: []string{"missing"}})
	if err != nil || images.Rows == nil || len(images.Rows) != 0 {
		t.Fatalf("images=%+v err=%v", images, err)
	}
	usage, err := client.AIUsageByIteration(t.Context(), modproto.AIUsageByIterationRequest{TaskKeys: []string{"missing"}, IncludeFallbackVersions: true})
	if err != nil || usage.Rows == nil || len(usage.Rows) != 0 || usage.FallbackVersions == nil || len(usage.FallbackVersions) != 0 {
		t.Fatalf("usage=%+v err=%v", usage, err)
	}
}
