package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/scriptproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const handoffWorkflow = `schema_version: 1
name: continuity
workflow_version: 1.0.0
initial_status: work
env:
  BARRIER: %q
artifacts:
  - name: proof
sources:
  - {name: incoming, script: ./run, every: 10m, timeout: 1m}
statuses:
  - id: work
    owner: {pool: writers}
    transitions:
      - {on: submit, to: done, checks: [{script: ./run, timeout: 1m}]}
      - {on: wait, to: watching}
  - id: watching
    owner: script
    watch: {script: ./run, every: 10m, timeout: %s}
    transitions: [{on: ready, to: done}]
  - {id: done, terminal: true}
`

// A plausible result precedes the barrier. Only the recorder knows the exit.
const handoffScript = `#!/usr/bin/env python3
import json, os, pathlib, time
root = pathlib.Path(os.environ["BARRIER"])
if "TARIBOY_SOURCE_NAME" in os.environ:
    kind, result = "source", {"items": [{"key":"one", "title":"From source"}]}
elif "TARIBOY_WORKFLOW_OUTCOME" in os.environ:
    kind, result = "check", {"artifacts":{"proof":os.environ["TEST_TOKEN"]}}
else:
    kind, result = "watch", {"outcome":"ready"}
pathlib.Path(os.environ["TARIBOY_RESULT_FILE"]).write_text(json.dumps(result))
print("started", kind, flush=True)
with (root / kind).open("a") as f:
    print(os.getpid(), os.getppid(), file=f)
until = time.monotonic() + 40
while not (root / ("release-" + kind)).exists():
    if time.monotonic() > until:
        raise SystemExit(25)
    time.sleep(.025)
print("finished", kind)
`

type handoffRun struct {
	id, pid      int
	started, log string
}

type handoffFixture struct {
	t                  *testing.T
	base, runtime, dir string
	checkPath          string
	db                 *sql.DB
	d                  *moduleDaemon
	before             map[string]handoffRun
}

func (f *handoffFixture) start() {
	f.d = startTasksDaemon(f.t, f.base, Options{Onboarding: "off", runtimeDir: f.runtime})
}

func (f *handoffFixture) handoff() {
	f.t.Helper()
	if err := os.WriteFile(f.d.p.HandoffMarker(), nil, 0600); err != nil {
		f.t.Fatal(err)
	}
	f.d.stop()
	if f.t.Failed() {
		f.t.FailNow()
	}
}

func (f *handoffFixture) release(kinds ...string) {
	for _, kind := range kinds {
		if err := os.WriteFile(filepath.Join(f.dir, "release-"+kind), nil, 0600); err != nil {
			f.t.Error(err)
		}
	}
}

func (f *handoffFixture) exec(query string) {
	f.t.Helper()
	if _, err := f.db.Exec(query); err != nil {
		f.t.Fatal(err)
	}
}

func (f *handoffFixture) count(query string, want int) {
	f.t.Helper()
	var got int
	if err := f.db.QueryRow(query).Scan(&got); err != nil || got != want {
		f.t.Errorf("%s = %d, %v, want %d", query, got, err, want)
	}
}

func (f *handoffFixture) rows(state string) map[string]handoffRun {
	f.t.Helper()
	rows, err := f.db.Query(`SELECT kind,id,pid,started_at,log_path FROM task_script_runs WHERE state=? AND pid IS NOT NULL
		UNION ALL SELECT 'source',id,pid,started_at,log_path FROM task_queue_source_runs WHERE state=? AND pid IS NOT NULL`, state, state)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	runs := map[string]handoffRun{}
	for rows.Next() {
		var kind string
		var r handoffRun
		if err := rows.Scan(&kind, &r.id, &r.pid, &r.started, &r.log); err != nil {
			f.t.Fatal(err)
		}
		if _, ok := runs[kind]; ok {
			f.t.Fatalf("duplicate %s", kind)
		}
		runs[kind] = r
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return runs
}

func (f *handoffFixture) waitAtBarriers(deadline time.Time, kinds ...string) map[string]handoffRun {
	f.t.Helper()
	var runs map[string]handoffRun
	if !testutil.WaitFor(time.Until(deadline), func() bool {
		runs = f.rows("running")
		for _, kind := range kinds {
			run, ok := runs[kind]
			if !ok {
				return false
			}
			data, err := os.ReadFile(filepath.Join(f.dir, kind))
			if err != nil || !strings.HasPrefix(string(data), fmt.Sprint(run.pid, " ")) {
				return false
			}
		}
		return len(runs) == len(kinds)
	}) {
		f.t.Fatalf("runs did not reach barriers for %v: %v", kinds, runs)
	}
	return runs
}

func (f *handoffFixture) waitExit(kinds ...string) {
	f.t.Helper()
	for _, kind := range kinds {
		if !testutil.WaitFor(10*time.Second, func() bool {
			raw, err := os.ReadFile(filepath.Join(f.dir, kind))
			if os.IsNotExist(err) {
				return true
			}
			if err != nil || len(raw) == 0 || raw[len(raw)-1] != '\n' {
				return false
			}
			for line := range strings.Lines(string(raw)) {
				var script, recorder int
				if _, err := fmt.Sscanln(line, &script, &recorder); err != nil || script <= 1 || recorder <= 1 ||
					syscall.Kill(-script, 0) != syscall.ESRCH || syscall.Kill(recorder, 0) != syscall.ESRCH {
					return false
				}
			}
			return true
		}) {
			f.t.Errorf("%s group or recorder still present", kind)
		}
	}
}

func startWorkflowRuns(t *testing.T, base, watchTimeout string) *handoffFixture {
	t.Helper()
	f := &handoffFixture{t: t, base: base, runtime: testutil.ShortDir(t), dir: t.TempDir()}
	f.start()
	absolute, err := filepath.Abs(base)
	if err != nil {
		t.Fatal(err)
	}
	f.db = openTasksDB(t, absolute)
	f.bindWorkflow(watchTimeout)
	sock := f.d.p.Socket()
	// Let the source claim commit before writing through the fixture's second connection.
	deadline := time.Now().Add(12 * time.Second)
	f.waitAtBarriers(deadline, "source")
	create := func() string {
		raw := workflowRequest(t, sock, "POST", "/api/tasks", `{"queue":"DEV","title":"Test"}`)
		var result struct{ Result struct{ Key string } }
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Result.Key == "" {
			t.Fatal(raw, err)
		}
		return "/api/tasks/" + result.Result.Key
	}
	// Seed a failed request so the customer can retry without starting a harness.
	f.checkPath = create()
	f.exec(`INSERT INTO task_transition_requests(task_id,visit_id,outcome,message,actor,state,created_at)
		SELECT task_id,id,'submit','','agent:writer','failed',entered_at FROM task_status_visits`)
	workflowRequest(t, sock, "POST", f.checkPath+"/workflow/requests/1/retry", `{}`)
	// Keep startup delays out of the short watch's timeout.
	f.waitAtBarriers(deadline, "source", "check")
	workflowRequest(t, sock, "POST", create()+"/workflow/move", `{"to":"watching"}`)
	f.before = f.waitAtBarriers(deadline, "source", "check", "watch")
	return f
}

func (f *handoffFixture) bindWorkflow(watchTimeout string) {
	t := f.t
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Workflowfile.yaml"), fmt.Appendf(nil, handoffWorkflow, f.dir, watchTimeout), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "run"), []byte(handoffScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.release("check", "watch", "source")
		f.waitExit("check", "watch", "source")
	})
	sock := f.d.p.Socket()
	if op := workflowBuildReply(t, sock, fmt.Sprintf(`{"path":%q,"wait":true}`, src)); op.Status != "succeeded" {
		t.Fatal(op)
	}
	f.d.createAgent(t, "writer", "context")
	workflowRequest(t, sock, "POST", "/api/task-queues", `{"prefix":"DEV","name":"Dev"}`)
	workflowRequest(t, sock, "PATCH", "/api/task-queues/DEV/pools/writers", `{"agents":["writer"],"revision":0,"idempotency_key":"pool"}`)
	workflowRequest(t, sock, "PUT", "/api/task-queues/DEV/secrets/TEST_TOKEN", `{"value":"original-fixture"}`)
	workflowRequest(t, sock, "PUT", "/api/task-queues/DEV/workflow", `{"ref":"continuity:latest"}`)
}

func TestWorkflowHandoff(t *testing.T) {
	// Sequential because the replacement starts in another working directory.
	host := t.TempDir()
	selected := filepath.Join(host, "selected")
	if err := os.Symlink(newModuleBase(t), selected); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	t.Chdir(host)
	f := startWorkflowRuns(t, "selected", "1m")
	f.handoff()
	for kind, r := range f.before {
		if !strings.HasPrefix(r.log, selected+string(filepath.Separator)) {
			t.Fatalf("%s log lost the selected root: %s", kind, r.log)
		}
		state, held, err := scriptproto.OpenState(scriptproto.StatePath(r.log))
		if state != nil {
			state.Close()
		}
		if err != nil || !held {
			t.Fatalf("%s recorder lost at handoff: held=%v, %v", kind, held, err)
		}
	}
	t.Chdir(t.TempDir())
	f.base = selected
	f.start()
	workflowRequest(t, f.d.p.Socket(), "PUT", "/api/task-queues/DEV/secrets/TEST_TOKEN", `{"value":"rotated-fixture"}`)
	f.release("check", "source", "watch")
	if !testutil.WaitFor(10*time.Second, func() bool { return len(f.rows("finished")) == 3 }) {
		t.Fatalf("finished: %v", f.rows("finished"))
	}
	f.count("SELECT count(*) FROM task_script_runs WHERE exit_code=0 AND verdict IN ('pass','outcome')", 2)
	f.count("SELECT count(*) FROM task_queue_source_runs WHERE exit_code=0 AND verdict='items' AND tasks_created=1", 1)
	f.count("SELECT count(*) FROM task_queue_source_items", 1)
	f.count("SELECT count(*) FROM tasks WHERE title='From source'", 1)
	f.count("SELECT count(*) FROM task_transition_requests WHERE state='applied'", 2)
	f.count("SELECT count(*) FROM task_artifacts WHERE value='[redacted]'", 1)
	for kind, route := range map[string]string{
		"source": "/api/task-queues/DEV/source-runs/%d/log",
		"check":  f.checkPath + "/workflow/runs/%d/log",
	} {
		path := fmt.Sprintf(route, f.before[kind].id)
		if body := workflowRequest(t, f.d.p.Socket(), "GET", path, ""); !strings.Contains(body, "finished "+kind) {
			t.Errorf("missing %s log after adoption", kind)
		}
	}
	for kind, r := range f.rows("finished") {
		if r != f.before[kind] {
			t.Fatalf("%s changed from %+v to %+v", kind, f.before[kind], r)
		}
		starts, err := os.ReadFile(filepath.Join(f.dir, kind))
		if err != nil || strings.Count(string(starts), "\n") != 1 || !strings.HasPrefix(string(starts), fmt.Sprint(r.pid, " ")) {
			t.Errorf("%s launches = %q %v", kind, starts, err)
		}
		log, err := os.ReadFile(r.log)
		if err != nil || !strings.Contains(string(log), "started "+kind+"\nfinished "+kind+"\n") {
			t.Errorf("%s log mismatch %v", kind, err)
		}
	}
}

// Read the child log to prove the SQL abort happened.
func TestWorkflowHandoffGap(t *testing.T) {
	f := startWorkflowRuns(t, newModuleBase(t), "4s")
	f.handoff()
	gapStart := store.FormatTime(time.Now())
	f.release("check", "source")
	f.waitExit("check", "source", "watch")
	gapEnd := store.FormatTime(time.Now())

	// Hold both successful results until an operator cancels and unbinds.
	f.exec(`CREATE TRIGGER reject_check BEFORE UPDATE OF state ON task_script_runs
		WHEN OLD.kind = 'check' BEGIN SELECT RAISE(ABORT, 'fixture check abort'); END`)
	f.exec(`CREATE TRIGGER reject_source BEFORE UPDATE OF state ON task_queue_source_runs
		BEGIN SELECT RAISE(ABORT, 'fixture source abort'); END`)
	f.start()
	log := filepath.Join(f.d.p.ModulesDir(), "tasks", "logs", "module.log")
	if !testutil.WaitFor(10*time.Second, func() bool {
		data, _ := os.ReadFile(log)
		return strings.Contains(string(data), "fixture check abort") && strings.Contains(string(data), "fixture source abort")
	}) {
		t.Fatal("missing failed completion attempts")
	}
	workflowRequest(t, f.d.p.Socket(), "POST", f.checkPath+"/cancel", `{}`)
	workflowRequest(t, f.d.p.Socket(), "DELETE", "/api/task-queues/DEV/workflow?revision=1", "")
	f.handoff()
	f.count("SELECT count(*) FROM task_artifacts", 0)
	f.count("SELECT count(*) FROM task_queue_source_items", 0)
	f.exec("DROP TRIGGER reject_check")
	f.exec("DROP TRIGGER reject_source")
	f.start()
	if !testutil.WaitFor(10*time.Second, func() bool { return len(f.rows("cancelled")) == 2 }) {
		t.Fatal("late cancellation or unbind was lost")
	}
	f.count("SELECT count(*) FROM task_artifacts", 0)
	f.count("SELECT count(*) FROM task_queue_source_items", 0)
	f.count("SELECT count(*) FROM task_script_runs WHERE kind='check' AND exit_code=0 AND verdict='pass'", 1)
	f.count("SELECT count(*) FROM task_queue_source_runs WHERE exit_code=0 AND verdict='items' AND tasks_created=0", 1)
	f.count("SELECT count(*) FROM task_script_runs WHERE kind='watch' AND verdict='failure' AND message='the script timed out'", 1)
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM (SELECT finished_at FROM task_script_runs UNION ALL SELECT finished_at FROM task_queue_source_runs)
		WHERE finished_at BETWEEN ? AND ?`, gapStart, gapEnd).Scan(&n); err != nil || n != 3 {
		t.Fatalf("%d finish times during outage, want 3, err=%v", n, err)
	}
}

func TestWorkflowHandoffThenStop(t *testing.T) {
	f := startWorkflowRuns(t, newModuleBase(t), "1m")
	f.handoff()
	f.release("source")
	f.waitExit("source")
	// Simulate a launch with result.json and no recorder evidence.
	if err := os.Remove(scriptproto.StatePath(f.before["source"].log)); err != nil {
		t.Fatal(err)
	}
	f.start()
	if !testutil.WaitFor(10*time.Second, func() bool { return f.rows("interrupted")["source"] == f.before["source"] }) {
		t.Fatal("unverified result accepted or left running")
	}
	f.count("SELECT count(*) FROM task_queue_source_items", 0)
	f.d.stop()
	f.waitExit("check", "watch")
	if got := f.rows("interrupted"); len(got) != 3 {
		t.Fatalf("ordinary stop did not interrupt adopted scripts: %v", got)
	}
}

// Sequential because the daemon and the sibling use isolated environment variables.
func TestWorkflowHandoffTasksStartup(t *testing.T) {
	dir := tasksModuleBinaries(t)
	for _, mode := range []string{"stop", "disable", "verify", "seed", "recover"} {
		t.Run(mode, func(t *testing.T) {
			o := supervisedOptions(t, dir)
			p := paths.New(o.BaseDir)
			storetest.Seed(t, p.DB())
			buildBasicImage(t, p.ImagesDir(), "tasks")
			f := &handoffFixture{t: t, dir: t.TempDir(), d: startTasksDaemon(t, o.BaseDir, o)}
			f.bindWorkflow("1m")
			f.db = openTasksDB(t, o.BaseDir)
			before := f.waitAtBarriers(time.Now().Add(12*time.Second), "source")["source"]
			f.handoff()
			if got := f.rows("running")["source"]; got != before {
				t.Fatalf("lost recorder at handoff: %+v", got)
			}
			if mode == "stop" {
				f.d = startTasksAtReady(t, o.BaseDir, dir, o)
				f.d.stop()
			} else {
				f.interruptRecovery(o, mode)
			}
			if mode != "recover" {
				if got := f.rows("interrupted")["source"]; got != before {
					t.Fatalf("%s missed recorder: %+v", mode, got)
				}
				return
			}
			f.count("SELECT count(*) FROM task_queue_source_items", 1)
			f.count("SELECT count(*) FROM tasks WHERE title='From source'", 1)
			if got := f.rows("finished")["source"]; got != before {
				t.Fatalf("duplicate run: %+v", got)
			}
		})
	}
}

func (f *handoffFixture) interruptRecovery(o Options, mode string) {
	t := f.t
	ctx, cancel := context.WithCancel(t.Context())
	children := make(chan modulehost.ProcHandle, 2)
	o.moduleRunner = taskRunner{started: func(child modulehost.ProcHandle) {
		select {
		case children <- child:
		case <-ctx.Done():
		}
	}}
	// Block the real child's calls before reference confirmation or during
	// recovery. Canceling the child always releases its pending HTTP request.
	held := make(chan chan struct{}, 2)
	var resumed atomic.Bool
	o.wrapCoreAPI = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			matches := r.URL.Path == modproto.APIPrefix+"agent-references" && r.Method == "GET"
			switch mode {
			case "seed":
				matches = r.URL.Path == modproto.APIPrefix+"agent-references" && r.Method == "PATCH"
			case "recover", "disable":
				matches = r.URL.Path == modproto.APIPrefix+"events"
			}
			if matches && !resumed.Load() {
				if r.Method == "PATCH" {
					_, _ = io.Copy(io.Discard, r.Body)
				}
				release := make(chan struct{})
				select {
				case held <- release:
				case <-r.Context().Done():
					return
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
	done := make(chan error, 1)
	o.Ready = func() {}
	restore := isolateTasksDaemon(t, o.BaseDir, o.runtimeDir)
	go func() { done <- Run(ctx, daemonTestOptions(o)) }()
	stop := func() {
		defer restore()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(15 * time.Second):
			t.Error("did not stop")
		}
	}
	stop = sync.OnceFunc(stop)
	t.Cleanup(stop)
	first := awaitTaskLaunch(t, children)
	awaitTaskLaunch(t, held)
	waitAnswer(t, f.d.p.Socket(), "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
	if mode == "verify" {
		stop()
		return
	}
	if mode == "disable" || mode == "seed" {
		if _, err := f.d.cl.Call("POST", "/api/modules/tasks/disable", nil); err != nil {
			t.Fatal(err)
		}
		return
	}
	f.release("source")
	f.waitExit("source")
	f.count("SELECT count(*) FROM task_queue_source_items", 0)
	killTaskChild(t, first)
	next := awaitTaskLaunch(t, children)
	release := awaitTaskLaunch(t, held)
	if first.Pid() == next.Pid() {
		t.Fatal("same Tasks PID after crash")
	}
	waitAnswer(t, f.d.p.Socket(), "GET", "/api/task-queues", 503, modproto.CodeModuleUnavailable)
	f.count("SELECT count(*) FROM task_queue_source_items", 0)
	resumed.Store(true)
	close(release)
	waitAnswer(t, f.d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
	f.count("SELECT count(*) FROM task_queue_source_items", 1)
	stop()
	for range 2 {
		d := startTasksAtReady(t, o.BaseDir, o.exeDir, Options{runtimeDir: o.runtimeDir, Onboarding: "off"})
		waitAnswer(t, d.p.Socket(), "GET", "/api/task-queues", 200, "TASK")
		d.stop()
	}
}
