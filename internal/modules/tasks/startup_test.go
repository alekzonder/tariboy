package tasksmodule

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/taskproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

func startupConfig(t *testing.T) RuntimeConfig {
	return RuntimeConfig{Version: "1", BaseDir: t.TempDir(), WorkflowsDir: t.TempDir(), CustomerLogin: "alice"}
}

// Sequential because the private fixture owns its environment.
func TestPrivateStartupGate(t *testing.T) {
	h := newPrivateFixture(t)
	reached := make(chan struct{})
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			if q.Method == http.MethodPatch {
				_, _ = io.Copy(io.Discard, q.Body)
				close(reached)
				<-q.Context().Done()
				return
			}
			api.ServeHTTP(w, q)
		})
	}, nil)
	p := NewProcess(startupConfig(t), "installation")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listening := make(chan struct{})
	done := make(chan error, 1)
	dir := privateDatabaseDir(t)
	cfg := modkit.ServeConfig{Workdir: dir, DaemonSocket: env.Socket, Token: env.Token, Socket: filepath.Join(testutil.ShortDir(t), "plugin.sock"), OnListening: func() { close(listening) }}
	go func() { done <- modkit.Serve(ctx, p.Module, p.Start, cfg) }()
	awaitRecovery(t, listening)
	cl := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", cfg.Socket)
	}}}
	call := func(method, path, body string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "http://tasks"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := cl.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want || want == 503 && !strings.Contains(string(raw), modproto.CodeModuleUnavailable) {
			t.Fatalf("%s = %d: %s (%v)", path, res.StatusCode, raw, err)
		}
		return string(raw)
	}
	if got := call("GET", "/health", "", 200); !strings.Contains(got, `"result":{}`) {
		t.Fatal(got)
	}
	call("POST", "/services/startup.status", "null", 400)
	if _, err := os.Stat(filepath.Join(dir, "tasks.db")); !os.IsNotExist(err) {
		t.Fatal("started before activation")
	}
	if got := call("POST", "/services/startup.status", "{}", 200); !strings.Contains(got, `"attempted":false`) || !strings.Contains(got, `"ready":false`) {
		t.Fatal(got)
	}
	awaitRecovery(t, reached)
	// Keep the first PATCH outstanding past the supervisor's five-second handshake bound.
	select {
	case err := <-done:
		t.Fatalf("service exited during recovery: %v", err)
	case <-time.After(5100 * time.Millisecond):
	}
	call("GET", "/health", "", 200)
	for _, path := range []string{
		"/commands/" + ProcessManifest("1").API.Commands[0].Path, "/tools/goal/set",
		"/services/metrics.snapshot", "/services/assessment.subject", "/services/task.titles",
		"/hooks/agent.export", "/hooks/agent.import", "/hooks/data.snapshot",
		"/hooks/iteration.prepare", "/hooks/agent.remove.check", "/deliver",
	} {
		call("POST", path, "{}", 503)
	}
	call("GET", streamRoute, "", 503)
	call("POST", "/hooks/module.stop", `{"reason":"handoff"}`, 200)
	cancel()
	if err := awaitRecovery(t, done); err != nil {
		t.Fatal(err)
	}
	holdPrivateLock(t, dir)()
}

func TestPrivateStartupStatus(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`{}`, `{"ready":false}`, `{"attempted":false}`, `{"ready":true,"attempted":false}`, `{"attempted":null,"ready":true}`} {
		if err := json.Unmarshal([]byte(body), &taskproto.StartupStatusResponse{}); err == nil {
			t.Errorf("accepted status %s", body)
		}
	}
}

// Sequential because the private fixture owns its environment.
func TestPrivateStartupInstallation(t *testing.T) {
	h := newPrivateFixture(t)
	tr := &referenceTrace{h: h, losePatch: 1}
	core := h.poolClient(tr.wrap)
	ctx := t.Context()
	dir := privateDatabaseDir(t)
	holdPrivateLock(t, dir)
	open := func(id string) *database {
		t.Helper()
		db, err := NewProcess(RuntimeConfig{}, id).openInstallation(ctx, dir, core)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	refuse := func(id string) {
		t.Helper()
		if db, err := NewProcess(RuntimeConfig{}, id).openInstallation(ctx, dir, core); err == nil {
			db.Close()
			t.Fatal("accepted uncertain database")
		}
	}
	refuse("")
	dirty := filepath.Join(dir, "unrelated")
	if err := os.WriteFile(dirty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	refuse("a")
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	db := open("a")
	info := db.file
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	refuse("b")
	db = open("a")
	if !os.SameFile(info, db.file) {
		t.Fatal("first open was replaced before patch")
	}
	p := NewProcess(startupConfig(t), "a")
	if _, err := p.recoverRuntime(ctx, db, core); err == nil {
		t.Fatal("lost reference reply accepted")
	}
	tr.checkEdits(3, "confirm")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = open("a")
	if !os.SameFile(info, db.file) {
		t.Fatal("first open was replaced after patch")
	}
	checkSchemaRows(t, db.reader, "SELECT prefix FROM task_queues", "TASK")
	checkSchemaRows(t, h.core.Reader(), "SELECT module FROM module_agent_reference_versions WHERE version!='0'", privateModule)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	h.seed(`INSERT INTO agents(name,image_ref,enabled) VALUES ('worker','bare',0); INSERT INTO module_agent_references VALUES('tasks-private-test','worker')`)
	refuse("b")
	if err := os.Rename(db.path, db.path+".saved"); err != nil {
		t.Fatal(err)
	}
	refuse("a")
	if _, err := os.Stat(db.path); !os.IsNotExist(err) {
		t.Fatal("replaced lost database")
	}
	const unreadable = "unreadable"
	if err := os.WriteFile(db.path, []byte(unreadable), 0600); err != nil {
		t.Fatal(err)
	}
	refuse("a")
	if data, err := os.ReadFile(db.path); err != nil || string(data) != unreadable {
		t.Fatalf("damaged file was changed: %q, %v", data, err)
	}
	tr.checkEdits(4, "confirm")
	checkSchemaRows(t, h.core.Reader(), "SELECT agent FROM module_agent_references", "worker")
}

// A stop racing the SDK start callback may only touch a verified, existing
// installation after activation. No core client is available for this path.
func TestPrivateStartupStopDuringOpen(t *testing.T) {
	// Sequential because the SDK lock fixture starts a module server.
	dir := privateDatabaseDir(t)
	holdPrivateLock(t, dir)
	cfg := startupConfig(t)
	stop := func(activated bool, reason string) error {
		t.Helper()
		p := NewProcess(cfg, "id")
		if activated {
			if _, err := p.status(t.Context(), taskproto.StartupStatusRequest{}); err != nil {
				t.Fatal(err)
			}
		}
		data, err := json.Marshal(modproto.StopRequest{Reason: reason})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.stop(t.Context(), data); err != nil {
			t.Fatal(err)
		}
		return p.Start(t.Context(), modkit.Env{Workdir: dir})
	}
	if err := stop(true, modproto.StopReasonStop); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tasks.db")); !os.IsNotExist(err) {
		t.Fatal("created database during stop")
	}
	db := openTestDatabase(t, dir)
	if _, err := db.writer.Exec("INSERT INTO installation VALUES(1,'other')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stop(false, modproto.StopReasonStop); err != nil {
		t.Fatalf("read installation before activation: %v", err)
	}
	if err := stop(true, modproto.StopReasonHandoff); err != nil {
		t.Fatalf("read installation during handoff: %v", err)
	}
	if err := stop(true, modproto.StopReasonDisable); err == nil || !strings.Contains(err.Error(), "installation mismatch") {
		t.Fatalf("did not verify installation on disable: %v", err)
	}
	db = openTestDatabase(t, dir)
	checkSchemaRows(t, db.reader, "SELECT id FROM installation", "other")
	checkSchemaRows(t, db.reader, "SELECT prefix FROM task_queues")
}

// Sequential because the private fixture owns its environment.
func TestPrivateStartupRecovery(t *testing.T) {
	h := newPrivateFixture(t)
	h.seedRecovery()
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('ai.limit.exhausted','worker','2026-09-03T11:59:32Z','{"module":"tasks","value":"T-2"}')`)
	h.privateExec(`INSERT INTO installation VALUES(1,'id')`)
	env := h.recoveryCore(nil, nil)
	cfg := startupConfig(t)
	var handled []string
	cfg.Hooks.BudgetEventHook = func(key string) error { handled = append(handled, key); return nil }
	for range 2 {
		p := NewProcess(cfg, "id")
		ctx, cancel := context.WithCancel(t.Context())
		r, err := p.recoverRuntime(ctx, h.db, modkit.NewClient(env.Socket, env.Token))
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if r.goalStore != h.db.goals || !r.workflow.enumerated || r.module.Hooks[modproto.HookAgentExport] == nil {
			t.Error("missing recovered runtime")
		}
		checkSchemaRows(t, h.db.reader, "SELECT name||':'||seq FROM task_event_cursor ORDER BY name", "budget:2", "iteration:1")
		checkSchemaRows(t, h.db.reader, recoveryEvidence, "1:finished")
		checkSchemaRows(t, h.core.Reader(), recoveryLetters)
		checkSchemaRows(t, h.db.reader, "SELECT json_extract(request,'$.if_recipient.source_seq') FROM task_mail_close_outbox", "1")
		cancel()
		r.stopRecovery()
		h.reopen()
	}
	if len(handled) != 1 || handled[0] != "T-2" {
		t.Fatalf("budget replay = %v", handled)
	}
}

// Sequential because the private fixture owns its environment.
func TestPrivateStartupDefaultQueueRequired(t *testing.T) {
	h := newPrivateFixture(t)
	h.privateExec(`INSERT INTO installation VALUES(1,'id'); CREATE TRIGGER reject_default BEFORE INSERT ON task_queues BEGIN SELECT RAISE(FAIL,'missing default'); END`)
	tr := &referenceTrace{h: h}
	if _, err := NewProcess(startupConfig(t), "id").recoverRuntime(t.Context(), h.db, h.poolClient(tr.wrap)); err == nil {
		t.Fatal("ignored failed queue seed")
	}
	tr.checkEdits(0)
}

// Sequential because the private fixture owns its environment.
func TestPrivateStartupWorkflowRecovery(t *testing.T) {
	h := newPrivateFixture(t)
	cfg := h.populate()
	cfg.Version, cfg.CustomerLogin = "1", "test"
	h.seed(`INSERT INTO module_events(seq,type,agent,ts,data) VALUES (23,'agent.changed','worker','2026-09-03T11:59:32Z','{}')`)
	watch := workflowIdentity{Kind: tasks.RunKindWatch, ID: 2, TaskKey: "FIX-2345", StartedAt: "2026-01-05T00:00:00Z"}
	state, err := watch.create(cfg.BaseDir)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	h.privateExec(`INSERT INTO installation VALUES(1,'id');
 UPDATE tasks SET workflow_digest=(SELECT workflow_digest FROM tasks WHERE id=1),workflow_status='work' WHERE id=2;
 INSERT INTO tasks(id,task_key,queue_prefix,title,author,customer,created_at,updated_at,workflow_digest,workflow_status)
 SELECT 3,'FIX-klmn','FIX','Task','agent:worker','user:test','then','now',workflow_digest,'work' FROM tasks WHERE id=1;
 INSERT INTO task_status_visits(id,task_id,sequence,status_id,entered_at,entered_by)
 VALUES (2,2,1,'work','then','now'),(3,3,1,'work','then','now');
 INSERT INTO task_script_runs(id,task_id,visit_id,kind,script,run_as,state,created_at,started_at)
 VALUES (2,2,2,'watch','./scripts/pass.sh','queue','running','then',?),
 (3,3,3,'check','./scripts/pass.sh','queue','pending','then','')`, watch.StartedAt)
	env := h.recoveryCore(nil, nil)
	r, err := NewProcess(cfg, "id").recoverRuntime(t.Context(), h.db, modkit.NewClient(env.Socket, env.Token))
	if err != nil {
		t.Fatal(err)
	}
	defer r.stopRecovery()
	for _, id := range append([]workflowIdentity{watch}, privateRuns...) {
		if run := r.workflow.runs[id]; run == nil || run.done != nil || run.dir == "" {
			t.Fatalf("missing active %s", id.Kind)
		}
	}
	checkSchemaRows(t, h.db.reader, "SELECT state FROM task_script_runs WHERE id=3", "pending")
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='budget'", "22")
}

// Sequential because the private fixture owns its environment.
func TestTasksStartupRegistration(t *testing.T) {
	for _, path := range []string{"mail/addresses", "ai/limits"} {
		for _, failure := range []string{"lost", "refused"} {
			t.Run(path+"/"+failure, func(t *testing.T) { checkRegistration(t, path, failure) })
		}
	}
}

func checkRegistration(t *testing.T, path, failure string) {
	h := newPrivateFixture(t)
	h.seedRecovery()
	h.privateExec("INSERT INTO installation VALUES(1,'id'); UPDATE tasks SET budget_usd=1 WHERE task_key='T-2'")
	h.stop()
	reached := make(chan string, 10)
	release := make(chan struct{})
	mail := make(chan string, 10)
	var attempts atomic.Int32
	env := h.recoveryCore(func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
			route := strings.TrimPrefix(q.URL.Path, modproto.APIPrefix)
			switch route {
			case "mail/send", "mail/close":
				mail <- route
			case "mail/addresses", "ai/limits":
				reached <- route
				select {
				case <-q.Context().Done():
					return
				case <-release:
				}
				if path == route && attempts.Add(1) == 1 {
					if failure == "refused" {
						http.Error(w, "refused", 400)
						return
					}
					// Commit and lose the reply. A retry of the same limits changes zero.
					rec := httptest.NewRecorder()
					api.ServeHTTP(rec, q)
					if rec.Code != 200 {
						t.Errorf("commit = %d %s", rec.Code, rec.Body)
					}
					_, _ = io.WriteString(w, `{"ok":true`)
					return
				}
			}
			api.ServeHTTP(w, q)
		})
	}, nil)
	cfg := startupConfig(t)
	ticks := make(chan struct{}, 10)
	cfg.Hooks.BeforeLimitsSync = func(context.Context) { ticks <- struct{}{} }
	p := NewProcess(cfg, "id")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- modkit.Serve(ctx, p.Module, p.Start, modkit.ServeConfig{Workdir: h.dir, DaemonSocket: env.Socket, Token: env.Token, Socket: filepath.Join(testutil.ShortDir(t), "tasks.sock")})
	}()
	defer func() {
		cancel()
		if err := awaitRecovery(t, done); err != nil {
			t.Error(err)
		}
	}()
	status := func() taskproto.StartupStatusResponse {
		r, err := p.status(ctx, taskproto.StartupStatusRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	blocked := func(attempted bool) {
		t.Helper()
		if s := status(); s.Ready || s.Attempted != attempted {
			t.Fatalf("early status: %+v", s)
		}
		select {
		case route := <-mail:
			t.Fatalf("early %s", route)
		default:
		}
	}
	blocked(false)
	for _, route := range []string{"mail/addresses", "ai/limits"} {
		if got := awaitRecovery(t, reached); got != route {
			t.Fatalf("first pass = %s want %s", got, route)
		}
		blocked(false)
		release <- struct{}{}
	}
	if !testutil.WaitFor(2*time.Second, func() bool { return status().Attempted }) {
		t.Fatal("no attempt")
	}
	blocked(true)
	if path == "ai/limits" && failure == "refused" {
		for range 3 {
			awaitRecovery(t, ticks)
		}
		blocked(true)
		if attempts.Load() != 1 {
			t.Fatal("ignored refusal delay")
		}
		return
	}
	if got := awaitRecovery(t, reached); got != path {
		t.Fatalf("retry = %s want %s", got, path)
	}
	blocked(true)
	release <- struct{}{}
	if !testutil.WaitFor(3*time.Second, func() bool { return status().Ready }) {
		t.Fatal("not ready after retry")
	}
	if got := awaitRecovery(t, mail); got != "mail/close" {
		t.Fatalf("first publication = %s", got)
	}
	if got := awaitRecovery(t, mail); got != "mail/send" {
		t.Fatalf("after close = %s", got)
	}
	select {
	case route := <-reached:
		t.Fatalf("extra registration %s", route)
	default:
	}
}
