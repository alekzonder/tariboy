package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/audit"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/core/telemetry"
)

func TestMailRuntimeAliasRefreshAndOwnership(t *testing.T) {
	t.Parallel()
	testRuntimeAlias(t, "tariboy-mail", "tmail")
}

// testRuntimeAlias checks that a runtime link follows the newest payload and
// never replaces a command it does not own.
func testRuntimeAlias(t *testing.T, payloadName, linkName string) {
	runtimeDir := t.TempDir()
	for _, value := range []string{"old", "new"} {
		bundle := t.TempDir()
		payload := filepath.Join(bundle, payloadName)
		if err := os.WriteFile(payload, []byte("#!/bin/sh\nprintf '"+value+"\\n'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		binDir, err := prepareRuntimeBin(bundle, runtimeDir)
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(filepath.Join(binDir, linkName)).Output()
		if err != nil || strings.TrimSpace(string(out)) != value {
			t.Fatalf("alias output = %q, err = %v", out, err)
		}
	}
	for _, kind := range []string{"file", "foreign-link", "directory"} {
		t.Run(kind, func(t *testing.T) {
			bundle, runtimeDir := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(bundle, payloadName), []byte("#!/bin/sh\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			binDir := filepath.Join(runtimeDir, "bin")
			if err := os.Mkdir(binDir, 0o700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(binDir, linkName)
			switch kind {
			case "file":
				if err := os.WriteFile(link, []byte("user-owned"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "foreign-link":
				if err := os.Symlink("/bin/sh", link); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Mkdir(link, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := prepareRuntimeBin(bundle, runtimeDir); err == nil {
				t.Fatal("occupied runtime command was replaced")
			}
			if kind == "foreign-link" {
				if target, err := os.Readlink(link); err != nil || target != "/bin/sh" {
					t.Fatalf("foreign target = %q, err = %v", target, err)
				}
			}
		})
	}
}

func TestRecordEventAgentScopedGoesToAuditFile(t *testing.T) {
	t.Parallel()
	agentsDir := t.TempDir()
	reg := audit.NewRegistry(
		func(a string) string { return agentdir.New(agentsDir, a).AuditLog() },
		func() time.Time { return time.Unix(0, 0).UTC() },
	)
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	Recorder{log: log, audit: reg}.Record("manager", "shim", `{"line":"boom"}`)

	evs, err := audit.ReadEvents(agentdir.New(agentsDir, "manager").AuditLog(), 0, 0)
	if err != nil || len(evs) != 1 {
		t.Fatalf("read = %d evs err=%v", len(evs), err)
	}
	if evs[0].Type != "shim" || evs[0].Data["line"] != "boom" {
		t.Fatalf("event = %+v", evs[0])
	}
}

// TestTelemetryNoopSetupShutdown pins the daemon's default observability path:
// with no OTLP endpoint, telemetry.Setup installs no-op providers (Enabled ==
// false) and Shutdown is a clean no-op. This is the path exercised by every
// daemon boot in these tests (no OTEL_EXPORTER_OTLP_ENDPOINT is set), so a
// non-nil logger is passed as Run does — Setup may log.Warn with no nil guard.
func TestTelemetryNoopSetupShutdown(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	tel, err := telemetry.Setup(context.Background(),
		telemetry.Config{Endpoint: "", ServiceName: "tariboy"}, log)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if tel.Enabled() {
		t.Fatal("providers must be disabled with no endpoint")
	}
	if err := tel.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown no-op must be clean: %v", err)
	}
}

func TestRunServesAndShutsDown(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	storetest.Seed(t, paths.New(base).DB())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error"})) }()

	sock := paths.New(base).Socket()
	c := client.New(sock)
	waitDaemonReady(t, base)
	raw, err := c.Call("GET", "/api/daemon/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	json.Unmarshal(raw, &st)
	if st["base_dir"] != base {
		t.Fatalf("status base_dir = %v", st["base_dir"])
	}
	images := &image.Store{Dir: paths.New(base).ImagesDir()}
	if !images.Exists(image.BareRef) || images.Exists(image.Ref{Name: "basic", Tag: "latest"}) {
		t.Fatalf("fresh daemon images: bare=%v basic=%v", images.Exists(image.BareRef), images.Exists(image.Ref{Name: "basic", Tag: "latest"}))
	}
	if _, err := os.Stat(filepath.Join(base, "store", "versions")); !os.IsNotExist(err) {
		t.Fatalf("fresh daemon created versioned Store: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not shut down")
	}
}

func TestRunTaskGoalInitialScanUsesPublishHookAndStops(t *testing.T) {
	base := t.TempDir()
	t.Setenv("TARIBOY_RUNTIME_DIR", t.TempDir())
	stubHarness := filepath.Join(t.TempDir(), "stub-harness")
	if err := os.WriteFile(stubHarness, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_STUB_HARNESS", stubHarness)
	imagesDir := filepath.Join(base, "images")
	buildBasicImage(t, imagesDir)
	manifest, err := (&image.Store{Dir: imagesDir}).Inspect(image.Ref{Name: "basic", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}

	seed := storetest.OpenAt(t, filepath.Join(base, "tariboyd.db"))
	startTasksDaemon(t, base, Options{}).stop()
	private := openTasksDB(t, base)
	worker := agent.Agent{
		Name: "worker", ImageRef: "basic:latest", ImageDigest: manifest.Digest, HarnessType: "stub", Cwd: t.TempDir(),
		Enabled: true, GoalEnabled: true, Plugins: []string{"context"},
	}
	if err := agent.NewStore(seed).Create(worker); err != nil {
		t.Fatal(err)
	}
	if err := agentdir.Provision(
		agentdir.New(filepath.Join(base, "agents"), worker.Name), worker,
		&image.Store{Dir: imagesDir}, image.Ref{Name: "basic", Tag: "latest"},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := private.Exec(`INSERT INTO task_queues(prefix,name,created_at,updated_at)
		VALUES ('GOAL','Goals','2020-01-01T00:00:00Z','2020-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := private.Exec(`INSERT INTO tasks(
		task_key,queue_prefix,title,status,author,customer,assignee,created_at,updated_at)
		VALUES ('GOAL-9xk2','GOAL','Goal','open','user:customer','user:customer','agent:worker',
		'2020-01-01T00:00:00Z','2020-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	bins := tasksModuleBinaries(t)
	defer isolateTasksDaemon(t, base, "")()
	spawner := &captureSpawner{fired: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, daemonTestOptions(Options{
			BaseDir: base, Listen: "unix", HTTPAddr: "", LogLevel: "error", Spawner: spawner, exeDir: bins,
		}))
	}()

	select {
	case <-spawner.fired:
		// interval_s=0 leaves the mail wake hook as the only route that can
		// wake this agent and reach the injected spawner.
	case err := <-done:
		cancel()
		t.Fatalf("daemon returned before reminder wake: %v", err)
	case <-time.After(15 * time.Second):
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("daemon did not stop after reminder wake timeout")
		}
		t.Fatal("task goal initial scan did not publish through the wake hook")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not await task reminder shutdown")
	}

	reopened, err := store.Open(filepath.Join(base, "tariboyd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	// An end of the woken iteration, which ran with this Goal, closes the letter.
	var recipient, kind, sender, data, closeNote string
	if err := reopened.DB.QueryRow(`SELECT recipient,kind,sender,data,close_note
		FROM mail WHERE idempotency_key='task-goal:worker:GOAL-9xk2:1:'`).Scan(&recipient, &kind, &sender, &data, &closeNote); err != nil {
		t.Fatal(err)
	}
	if recipient != "agent:worker" || kind != "task.goal" || sender != "system:goal" ||
		(closeNote != "" && !strings.HasPrefix(closeNote, "iteration-end:")) {
		t.Fatalf("goal = recipient:%q kind:%q sender:%q close_note:%q", recipient, kind, sender, closeNote)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["reason"] != "selected" || payload["task_key"] != "GOAL-9xk2" {
		t.Fatalf("payload = %#v", payload)
	}
	var letters int
	if err := reopened.DB.QueryRow(`SELECT COUNT(*) FROM mail WHERE kind='task.goal'`).Scan(&letters); err != nil {
		t.Fatal(err)
	}
	if letters != 1 {
		t.Fatalf("Goal letters = %d, want one open Goal letter", letters)
	}
}

func TestFreshDaemonStartsWithNoInstalledPlugins(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	storetest.Seed(t, paths.New(base).DB())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error"}))
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run returned %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("daemon did not shut down")
		}
	})

	c := client.New(paths.New(base).Socket())
	waitDaemonReady(t, base)
	raw, err := c.Call("GET", "/api/plugins", nil)
	if err != nil {
		t.Fatal(err)
	}
	var listing struct {
		Plugins []map[string]any `json:"plugins"`
		Count   int              `json:"count"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		t.Fatal(err)
	}
	if listing.Count != 0 || len(listing.Plugins) != 0 {
		t.Fatalf("fresh plugin list = %+v, want none without siblings", listing)
	}
}

func TestRunRejectsPublicTCPWithoutAuth(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), daemonTestOptions(Options{BaseDir: t.TempDir(), Listen: "tcp:0.0.0.0:0", LogLevel: "error"}))
	if err == nil {
		t.Fatal("public tcp without auth must fail")
	}
}

func TestRecordEventLogsOnError(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	s.Close() // subsequent AddEvent must fail (database is closed)
	var buf bytes.Buffer
	Recorder{log: slog.New(slog.NewTextHandler(&buf, nil)), store: s}.Record("", "daemon_start", "{}")
	if !strings.Contains(buf.String(), "failed to record daemon event") ||
		!strings.Contains(buf.String(), "kind=daemon_start") {
		t.Fatalf("warn not logged: %q", buf.String())
	}
}

func TestSecondDaemonRefusesWhenSocketLive(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	storetest.Seed(t, paths.New(base).DB())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error"})) }()

	p := paths.New(base)
	waitDaemonReady(t, base)
	if _, err := os.Stat(p.PidFile()); err != nil {
		t.Fatalf("pidfile missing while running: %v", err)
	}

	err := Run(ctx, daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error"}))
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second Run err = %v, want 'already running'", err)
	}

	cancel()
	<-done
	if _, err := os.Stat(p.PidFile()); !os.IsNotExist(err) {
		t.Fatalf("pidfile should be removed after shutdown, stat err = %v", err)
	}
}
