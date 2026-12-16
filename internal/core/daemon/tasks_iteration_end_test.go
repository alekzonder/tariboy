package daemon

// The end of an iteration and the changes of an agent reach Native Tasks as
// the events iteration.finished and agent.changed: a started daemon (the real
// loop and agent store, the event log, the tasks module served on its socket,
// the real task service and Goal reconciler) runs iterations whose harness a
// spawner stands in for.
//
// The tests that start a daemon are not parallel: t.Setenv points the stub
// harness at /usr/bin/true.

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// How the spawner ends an iteration.
const (
	spawnHold    = "hold"     // the harness runs until the test ends
	spawnDone    = "done"     // exit 0 after loop done
	spawnNotDone = "not_done" // exit 0 without loop done: no_i_am_done
	spawnFail    = "fail"     // the shim does not start: harness_error
)

// spawnStep is how the spawner ends one iteration; before, if set, runs
// first with the iteration id.
type spawnStep struct {
	end    string
	before func(id string)
}

// endSpawner stands in for the shim: the n-th iteration it starts ends as
// steps[n] says, a later one runs until the test ends.
type endSpawner struct {
	db    string
	mu    sync.Mutex
	steps []spawnStep
	ids   []string
	held  []string // result.json paths of the iterations that run
}

func (s *endSpawner) Start(argv, _ []string, _ string) error {
	dir := ""
	for i, a := range argv {
		if a == "--iteration-dir" && i+1 < len(argv) {
			dir = argv[i+1]
		}
	}
	if dir == "" {
		return errors.New("no --iteration-dir in the shim argv")
	}
	id := filepath.Base(dir)
	s.mu.Lock()
	step := spawnStep{end: spawnHold}
	if n := len(s.ids); n < len(s.steps) {
		step = s.steps[n]
	}
	s.ids = append(s.ids, id)
	result := filepath.Join(dir, "result.json")
	if step.end == spawnHold {
		s.held = append(s.held, result)
	}
	s.mu.Unlock()
	if step.before != nil {
		step.before(id)
	}
	switch step.end {
	case spawnFail:
		return errors.New("the harness did not start")
	case spawnDone:
		st, err := store.Open(s.db)
		if err != nil {
			return err
		}
		_, err = st.DB.Exec(`UPDATE iterations SET done_flag = 1, productive = 1 WHERE id = ?`, id)
		if cerr := st.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		fallthrough
	case spawnNotDone:
		return os.WriteFile(result, []byte(`{"exit_code":0}`), 0o600)
	}
	return nil
}

// iteration is the id of the n-th iteration the spawner started, once it
// started.
func (s *endSpawner) iteration(t *testing.T, n int) string {
	t.Helper()
	var id string
	if !testutil.WaitFor(20*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.ids) > n {
			id = s.ids[n]
		}
		return id != ""
	}) {
		t.Fatalf("iteration %d never started", n+1)
	}
	return id
}

// release ends the iterations that still run.
func (s *endSpawner) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, path := range s.held {
		_ = os.WriteFile(path, []byte(`{"exit_code":0}`), 0o600)
	}
	s.held = nil
}

// endDaemon is a daemon whose iterations an endSpawner runs, with the
// iteration.prepare calls of the loop recorded.
type endDaemon struct {
	*moduleDaemon
	tasksDB  *sql.DB
	sp       *endSpawner
	mu       sync.Mutex
	prepares []preparedCall
}

type preparedCall struct {
	req  modproto.IterationPrepareRequest
	resp modproto.IterationPrepareResponse
}

// newEndBase is a short base directory with a seeded database and the image
// basic:latest with the tasks capability.
func newEndBase(t *testing.T) string {
	t.Helper()
	base := testutil.ShortDir(t)
	storetest.Seed(t, paths.New(base).DB())
	buildBasicImage(t, filepath.Join(base, "images"), "tasks")
	return base
}

// Block the ordinary long poll before it reaches the event log. The
// non-waiting reads of recovery and hook drains still reach the core.
func holdReader(refuse *atomic.Bool) func(http.Handler) http.Handler {
	return beforeWorkerRequest("events", func(q *http.Request) {
		params := q.URL.Query()
		if !strings.Contains(params.Get("types"), modproto.EventIterationFinished) {
			return
		}
		if params.Get("wait_s") != "0" {
			<-q.Context().Done()
			return
		}
		if refuse != nil && refuse.Load() {
			panic(http.ErrAbortHandler)
		}
	})
}

// startEndDaemon starts the daemon on base with sp and the seams of opts.
func startEndDaemon(t *testing.T, base string, sp *endSpawner, opts Options) *endDaemon {
	t.Helper()
	sp.db = paths.New(base).DB()
	d := &endDaemon{sp: sp}
	opts.Spawner = sp
	opts.onPrepare = func(req modproto.IterationPrepareRequest, resp modproto.IterationPrepareResponse, _ bool, _ error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.prepares = append(d.prepares, preparedCall{req: req, resp: resp})
	}
	opts = workerOptions(t, base, opts)
	if opts.Modules == "off" {
		d.moduleDaemon = startTasksAtReady(t, base, tasksModuleBinaries(t), opts)
	} else {
		d.moduleDaemon = startTasksDaemon(t, base, opts)
		d.tasksDB = openTasksDB(t, base)
	}
	// Registered after the daemon's stop, so it runs first: the iterations
	// that still run end before the daemon stops.
	t.Cleanup(sp.release)
	return d
}

// prepared is the iteration.prepare call of iteration id, once it answered.
func (d *endDaemon) prepared(t *testing.T, id string) preparedCall {
	t.Helper()
	var call preparedCall
	if !testutil.WaitFor(20*time.Second, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, c := range d.prepares {
			if c.req.Iteration == id {
				call = c
				return true
			}
		}
		return false
	}) {
		t.Fatalf("iteration %s was never prepared", id)
	}
	return call
}

// worker creates and starts the agent name of basic:latest with the tasks
// capability.
func (d *endDaemon) worker(t *testing.T, name string) {
	t.Helper()
	d.loopAgent(t, name)
	if d.tasksDB != nil {
		waitGoalOwner(t, d.p.Socket(), name)
	}
	d.startWorker(t, name)
}

// A newly created agent is visible to an iteration only once the private
// owner sweep admits it. Preview verifies admission without writing a Goal.
func waitGoalOwner(t *testing.T, socket, name string) {
	t.Helper()
	waitAnswer(t, socket, "GET", "/api/agents/"+name+"/prompt", 200, `"name":"`+name+`"`)
}

func (d *endDaemon) startWorker(t *testing.T, name string) {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents/"+name+"/start", nil); err != nil {
		t.Fatal(err)
	}
}

// loopAgent creates the agent name of basic:latest with the stub harness and
// the tasks capability, not interactive: its iterations are woken by its
// letters and by exec, never by its start.
func (d *endDaemon) loopAgent(t *testing.T, name string) {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents", map[string]any{
		"name": name, "image": "basic:latest", "harness": "stub", "plugins": "context,tasks", "interactive": false,
	}); err != nil {
		t.Fatalf("create agent %s: %v", name, err)
	}
}

// sql runs a statement on the daemon's database.
func (d *endDaemon) sql(t *testing.T, query string, args ...any) {
	t.Helper()
	withStore(t, d.p.DB(), func(st *store.Store) {
		if _, err := st.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	})
}

// value reads one text value from the daemon's database ("" for no row).
func (d *endDaemon) value(t *testing.T, query string, args ...any) string {
	t.Helper()
	var v string
	withStore(t, d.p.DB(), func(st *store.Store) {
		if err := st.DB.QueryRow(query, args...).Scan(&v); err != nil && !strings.Contains(err.Error(), "no rows") {
			t.Fatal(err)
		}
	})
	return v
}

// goalLetter is one Goal letter of an agent as the mail table holds it.
type goalLetter struct {
	id, key, note, answeredAt, data string
}

func (d *endDaemon) goalLetters(t *testing.T, name string) []goalLetter {
	t.Helper()
	var out []goalLetter
	withStore(t, d.p.DB(), func(st *store.Store) {
		rows, err := st.DB.Query(`SELECT id, COALESCE(idempotency_key, ''), close_note, answered_at, data FROM mail
			WHERE recipient = ? AND kind = 'task.goal' ORDER BY seq`, "agent:"+name)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var l goalLetter
			if err := rows.Scan(&l.id, &l.key, &l.note, &l.answeredAt, &l.data); err != nil {
				t.Fatal(err)
			}
			out = append(out, l)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	})
	return out
}

// awaitGoalLetter waits for a Goal letter of name that ok accepts.
func (d *endDaemon) awaitGoalLetter(t *testing.T, name, what string, ok func(goalLetter) bool) goalLetter {
	t.Helper()
	var got goalLetter
	if !testutil.WaitFor(20*time.Second, func() bool {
		for _, l := range d.goalLetters(t, name) {
			if ok(l) {
				got = l
				return true
			}
		}
		return false
	}) {
		t.Fatalf("no Goal letter %s; letters %+v", what, d.goalLetters(t, name))
	}
	return got
}

// awaitEnd waits until iteration id is terminal and its iteration.finished
// event is in the log, and returns its status.
func (d *endDaemon) awaitEnd(t *testing.T, id string) string {
	t.Helper()
	var status string
	if !testutil.WaitFor(20*time.Second, func() bool {
		status = d.value(t, `SELECT status FROM iterations WHERE id = ?`, id)
		return status != "" && status != "running" &&
			d.value(t, `SELECT json_extract(data, '$.status') FROM module_events WHERE type = ? AND json_extract(data, '$.iteration') = ?`,
				modproto.EventIterationFinished, id) == status
	}) {
		t.Fatalf("iteration %s did not end (status %q)", id, status)
	}
	return status
}

// task creates a task through the operator API.
func (d *endDaemon) task(t *testing.T, body map[string]any) tasks.Task {
	t.Helper()
	return d.callTask(t, "POST", "/api/tasks", body)
}

// visit is the idle count of the open visit of task key and the iteration
// it counted last.
func (d *endDaemon) visit(t *testing.T, key string) string {
	t.Helper()
	return tasksValue(t, d.tasksDB, `SELECT v.idle_iterations || ':' || v.idle_last_iteration FROM task_status_visits v
		JOIN tasks t ON t.id = v.task_id WHERE t.task_key = ? AND v.left_at = ''`, key)
}

// newWorkflowBase is newEndBase with the agent worker and the queue DEV,
// bound to a workflow whose status develop the pool devs (worker) owns and
// which pauses a task after idle iterations in a row without a transition
// request. Create the pool and binding through the running child.
func newWorkflowBase(t *testing.T, idle int) string {
	t.Helper()
	base := newEndBase(t)
	d := startEndDaemon(t, base, &endSpawner{}, Options{})
	d.loopAgent(t, "worker")
	const source = `schema_version: 1
name: idle
workflow_version: 0.1.0
initial_status: develop
limits: { idle_iterations: %d }
statuses:
  - id: develop
    owner: { pool: devs }
    instructions: "./work.md"
    transitions: [{ on: ready, to: done }]
  - { id: done, terminal: true }
`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "work.md"), []byte("Work."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Workflowfile.yaml"), fmt.Appendf(nil, source, idle), 0600); err != nil {
		t.Fatal(err)
	}
	sock := d.p.Socket()
	op := workflowBuildReply(t, sock, fmt.Sprintf(`{"path":%q,"wait":true}`, dir))
	if op.Status != "succeeded" {
		t.Fatal(op)
	}
	workflowRequest(t, sock, "POST", "/api/task-queues", `{"prefix":"DEV","name":"Dev"}`)
	workflowRequest(t, sock, "PATCH", "/api/task-queues/DEV/pools/devs", `{"agents":["worker"],"revision":0,"idempotency_key":"pool-DEV"}`)
	workflowRequest(t, sock, "PUT", "/api/task-queues/DEV/workflow", `{"ref":"idle:0.1.0"}`)
	d.stop()
	return base
}

// closeAssignedNotice is the step before worker's first iteration on base
// ends: it waits for the notice that worker holds the workflow task and
// closes it, so the Goal letter is the agent's only letter and no notice
// that arrives late wakes another iteration (and its drain) before the test
// asks for one.
func closeAssignedNotice(t *testing.T, base string) func(string) {
	return func(string) {
		closed := func() bool {
			n := 0
			withStore(t, paths.New(base).DB(), func(st *store.Store) {
				res, err := st.DB.Exec(`UPDATE mail SET answered_at = ?, close_note = 'test'
					WHERE recipient = 'agent:worker' AND kind = 'task.assigned' AND answered_at = ''`, store.FormatTime(time.Now()))
				if err != nil {
					t.Error(err)
					return
				}
				rows, _ := res.RowsAffected()
				n = int(rows)
			})
			return n > 0
		}
		if !testutil.WaitFor(10*time.Second, closed) {
			t.Error("no task.assigned notice to worker")
		}
	}
}

// workflowTask starts worker and creates a task in DEV, which the dispatcher
// gives to worker; it returns the task once worker holds it.
func (d *endDaemon) workflowTask(t *testing.T, worker string) tasks.Task {
	t.Helper()
	d.startWorker(t, worker)
	task := d.task(t, map[string]any{"queue": "DEV", "title": "Build it"})
	if !testutil.WaitFor(20*time.Second, func() bool {
		return tasksValue(t, d.tasksDB, `SELECT assignee FROM tasks WHERE task_key = ?`, task.Key) == "agent:"+worker
	}) {
		t.Fatalf("task %s was never given to %s", task.Key, worker)
	}
	return task
}

// flexibleQueue creates the queue FLEX without a workflow.
func (d *endDaemon) flexibleQueue(t *testing.T) {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": "FLEX", "name": "Flexible"}); err != nil {
		t.Fatal(err)
	}
}

// One iteration of an agent working a flexible Goal ends done: the reader
// closes the Goal letter of the iteration with the note of its end, then the
// Goal reconcile of that end sends the next Goal letter keyed by the
// iteration id.
func TestAnIterationEndReachesTasksAsAnEvent(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	sp := &endSpawner{}
	base := newEndBase(t)
	// Let the first Goal letter arrive before ending its iteration, and
	// remove the cooldown on that delivery before the next reconciliation.
	d := startEndDaemon(t, base, sp, Options{})
	sp.mu.Lock()
	sp.steps = []spawnStep{{end: spawnDone, before: func(string) {
		if !testutil.WaitFor(10*time.Second, func() bool {
			res, err := d.tasksDB.Exec(`UPDATE task_agent_goals SET last_delivery_at='2000-01-01T00:00:00.000000000Z'
				WHERE agent='worker' AND last_delivery_at!=''`)
			if err != nil {
				t.Error(err)
				return true
			}
			n, err := res.RowsAffected()
			if err != nil {
				t.Error(err)
				return true
			}
			return n == 1
		}) {
			t.Error("the first Goal was not delivered")
		}
	}}}
	sp.mu.Unlock()
	d.flexibleQueue(t)
	d.worker(t, "worker")
	task := d.task(t, map[string]any{"queue": "FLEX", "title": "Write it", "assignee": "worker"})

	first := sp.iteration(t, 0)
	if status := d.awaitEnd(t, first); status != "done" {
		t.Fatalf("iteration %s ended %s; want done", first, status)
	}
	if got := d.prepared(t, first).resp.Focus.Key; got != task.Key {
		t.Fatalf("focus of %s = %q; want %s", first, got, task.Key)
	}
	next := d.awaitGoalLetter(t, "worker", "keyed by "+first, func(l goalLetter) bool { return strings.HasSuffix(l.key, ":"+first) })
	if !strings.Contains(next.data, `"reason":"iteration_completed"`) {
		t.Fatalf("next Goal letter = %+v; want the reason iteration_completed", next)
	}
	letters := d.goalLetters(t, "worker")
	if len(letters) < 2 || letters[0].note != "iteration-end:"+first || letters[0].answeredAt == "" {
		t.Fatalf("Goal letters = %+v; want the first closed by the end of %s", letters, first)
	}
}

// Review Focus 2: the background reader is held, so the end of a workflow
// task's iteration one idle iteration below its limit is applied by a drain
// of mail.tidy (the engine's peek after the iteration, or the next
// preparation's, whichever runs first), before the core reads the letters of
// the next preparation. That preparation answers without the task as the
// Goal (the end paused it), and the Goal letter the end closed is not among
// the letters the core sent.
func TestTheNextPreparationAppliesTheIdleEnd(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := newWorkflowBase(t, 1)
	sp := &endSpawner{steps: []spawnStep{{end: spawnNotDone, before: closeAssignedNotice(t, base)}}}
	d := startEndDaemon(t, base, sp, Options{wrapCoreAPI: holdReader(nil)})
	task := d.workflowTask(t, "worker")

	first := sp.iteration(t, 0)
	d.awaitEnd(t, first)
	if got := d.prepared(t, first).resp.Focus.Key; got != task.Key {
		t.Fatalf("focus of %s = %q; want %s", first, got, task.Key)
	}
	goal := d.awaitGoalLetter(t, "worker", "of the task", func(goalLetter) bool { return true })
	if _, err := d.cl.Call("POST", "/api/agents/worker/exec", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	second := sp.iteration(t, 1)
	call := d.prepared(t, second)
	if call.resp.Focus.Key == task.Key {
		t.Fatalf("the next iteration works %s; the end of %s paused it", task.Key, first)
	}
	for _, l := range call.req.Letters {
		if l.ID == goal.id {
			t.Fatalf("the letters of %s hold the Goal letter %s the end of %s closed", second, goal.id, first)
		}
	}
	if got := d.visit(t, task.Key); got != "1:"+first {
		t.Fatalf("visit = %q; want one idle iteration, %s", got, first)
	}
	if reason := tasksValue(t, d.tasksDB, `SELECT workflow_paused_reason FROM tasks WHERE task_key = ?`, task.Key); reason != tasks.PauseIdleIterations {
		t.Fatalf("pause = %q; want %s", reason, tasks.PauseIdleIterations)
	}
	if note := d.value(t, `SELECT close_note FROM mail WHERE id = ?`, goal.id); note != "iteration-end:"+first {
		t.Fatalf("close note of the Goal letter = %q", note)
	}
}

// Review Focus 2, the choice: with the reader held, a flexible Goal whose
// next Goal letter the delivery cooldown holds back, and one open letter
// about another task, the next iteration works that other task, as the
// synchronous order gave: the end closed the Goal's letters first.
func TestTheNextPreparationChoosesAfterTheEnd(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	sp := &endSpawner{steps: []spawnStep{{end: spawnNotDone}}}
	base := newEndBase(t)
	setup := startEndDaemon(t, base, &endSpawner{}, Options{})
	setup.loopAgent(t, "worker")
	setup.stop()
	d := startEndDaemon(t, base, sp, Options{wrapCoreAPI: holdReader(nil)})
	d.flexibleQueue(t)
	d.startWorker(t, "worker")
	goal := d.task(t, map[string]any{"queue": "FLEX", "title": "The Goal", "assignee": "worker", "priority": "P1"})
	other := d.task(t, map[string]any{"queue": "FLEX", "title": "Another", "assignee": "worker", "priority": "P3"})

	first := sp.iteration(t, 0)
	d.awaitEnd(t, first)
	if got := d.prepared(t, first).resp.Focus.Key; got != goal.Key {
		t.Fatalf("focus of %s = %q; want the Goal %s", first, got, goal.Key)
	}
	if !testutil.WaitFor(20*time.Second, func() bool {
		return d.value(t, `SELECT id FROM mail WHERE recipient = 'agent:worker' AND answered_at = ''
			AND json_extract(data, '$.task_key') = ?`, other.Key) != ""
	}) {
		t.Fatalf("no open letter about %s", other.Key)
	}
	if _, err := d.cl.Call("POST", "/api/agents/worker/exec", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	second := sp.iteration(t, 1)
	if got := d.prepared(t, second).resp.Focus.Key; got != other.Key {
		t.Fatalf("focus of %s = %q; want %s, the task of the letter left open", second, got, other.Key)
	}
	if n := len(d.goalLetters(t, "worker")); n != 1 {
		t.Fatalf("Goal letters = %d; the cooldown holds the next one back", n)
	}
}

// A runner error ends the iteration harness_error: the end closes the Goal
// letter, counts no idle iteration (the limit is 1, so a count would pause
// the task), and the Goal is sent again after its pause.
func TestARunnerErrorEndRedeliversTheGoal(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := newWorkflowBase(t, 1)
	sp := &endSpawner{steps: []spawnStep{{end: spawnFail, before: closeAssignedNotice(t, base)}}}
	d := startEndDaemon(t, base, sp, Options{})
	d.sql(t, `UPDATE agents SET goal_delivery_cooldown_s = 1 WHERE name = 'worker'`)
	task := d.workflowTask(t, "worker")

	first := sp.iteration(t, 0)
	if status := d.awaitEnd(t, first); status != "harness_error" {
		t.Fatalf("iteration %s ended %s; want harness_error", first, status)
	}
	retry := d.awaitGoalLetter(t, "worker", "sent again", func(l goalLetter) bool { return strings.Contains(l.data, `"reason":"retry"`) })
	letters := d.goalLetters(t, "worker")
	if letters[0].note != "iteration-end:"+first {
		t.Fatalf("Goal letters = %+v; want the first closed by the end of %s", letters, first)
	}
	second := sp.iteration(t, 1)
	if got := d.prepared(t, second).resp.Focus.Key; got != task.Key {
		t.Fatalf("focus of %s = %q; want %s again", second, got, task.Key)
	}
	if got := d.visit(t, task.Key); !strings.HasPrefix(got, "0:") {
		t.Fatalf("visit = %q; a harness error counts no idle iteration (retry letter %s)", got, retry.id)
	}
	if reason := tasksValue(t, d.tasksDB, `SELECT workflow_paused_reason FROM tasks WHERE task_key = ?`, task.Key); reason != "" {
		t.Fatalf("task paused %q after a harness error", reason)
	}
}

// Hold the reader and fail every drain so the daemon stops after the
// terminal write but before applying the end. Preparation continues and
// the next daemon over the same base applies the logged event once.
func TestAnEndWrittenBeforeAStopIsAppliedAfterTheRestart(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := newWorkflowBase(t, 3)
	sp := &endSpawner{steps: []spawnStep{{end: spawnNotDone, before: closeAssignedNotice(t, base)}}}
	var refuse atomic.Bool
	d := startEndDaemon(t, base, sp, Options{wrapCoreAPI: holdReader(&refuse)})
	refuse.Store(true) // Startup itself needs a successful recovery drain.
	task := d.workflowTask(t, "worker")
	first := sp.iteration(t, 0)
	if got := d.prepared(t, first).resp.Focus.Key; got != task.Key {
		t.Fatalf("focus of %s = %q; want %s", first, got, task.Key)
	}
	d.awaitEnd(t, first)
	d.stop()
	if got := d.visit(t, task.Key); got != "0:" {
		t.Fatalf("visit before the restart = %q; want the end not applied yet", got)
	}

	again := startEndDaemon(t, base, &endSpawner{}, Options{})
	if !testutil.WaitFor(20*time.Second, func() bool { return again.visit(t, task.Key) == "1:"+first }) {
		t.Fatalf("visit after the restart = %q; want one idle iteration, %s", again.visit(t, task.Key), first)
	}
	// The cursor moves past the event: a third start would not apply it again.
	again.awaitApplied(t, first)
	if got := again.visit(t, task.Key); got != "1:"+first {
		t.Fatalf("visit = %q; the end counts once", got)
	}
}

// Read the core event and the private cursor separately.
func (d *endDaemon) finishSequence(t *testing.T, id string) int {
	t.Helper()
	return countRows(t, d.p.DB(), `SELECT seq FROM module_events WHERE type=? AND json_extract(data,'$.iteration')=?`, modproto.EventIterationFinished, id)
}

func (d *endDaemon) applied(t *testing.T, seq int) bool {
	t.Helper()
	return tasksValue(t, d.tasksDB, `SELECT COUNT(*) FROM task_event_cursor WHERE name='iteration' AND seq >= ?`, seq) == "1"
}

func (d *endDaemon) awaitApplied(t *testing.T, id string) {
	t.Helper()
	seq := d.finishSequence(t, id)
	if !testutil.WaitFor(10*time.Second, func() bool { return d.applied(t, seq) }) {
		t.Fatalf("iteration cursor did not reach end %d of %s", seq, id)
	}
}

// Hold the preload for b's end while a prepares. The drain timeout
// bounds a's wait. The module test also holds completion under the lock.
func TestAPreparationDoesNotWaitForTheGoalReconcileOfAnotherEnd(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	var refuse, hold atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	signal := sync.OnceFunc(func() { close(entered) })
	pause := beforeWorkerRequest("agents/b/iterations/terminal", func(q *http.Request) {
		if hold.Load() {
			signal()
			select {
			case <-q.Context().Done():
			case <-release:
			}
		}
	})
	allow := func(req modproto.IterationPrepareRequest) {
		if req.Agent == "a" {
			hold.Store(true)
			refuse.Store(false)
		}
	}
	sp := &endSpawner{steps: []spawnStep{{end: spawnNotDone, before: func(string) { refuse.Store(true) }}}}
	base := newEndBase(t)
	setup := startEndDaemon(t, base, &endSpawner{}, Options{})
	setup.loopAgent(t, "a")
	setup.loopAgent(t, "b")
	setup.stop()
	d := startEndDaemon(t, base, sp, Options{
		wrapCoreAPI: func(next http.Handler) http.Handler { return holdReader(&refuse)(pause(next)) }, beforePrepare: allow})
	defer resume()
	d.startWorker(t, "a")
	d.startWorker(t, "b")
	if _, err := d.cl.Call("POST", "/api/agents/b/exec", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	ended := sp.iteration(t, 0)
	d.awaitEnd(t, ended)
	if _, err := d.cl.Call("POST", "/api/agents/a/exec", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(20 * time.Second):
		t.Fatalf("no drain applied the end of %s", ended)
	}
	started := sp.iteration(t, 1)
	if call := d.prepared(t, started); call.req.Agent != "a" {
		t.Fatalf("iteration %s is of %q; want a's", started, call.req.Agent)
	}
	if status := d.value(t, `SELECT status FROM iterations WHERE id=?`, started); status != "running" {
		t.Fatalf("a's iteration %s is %q while the reconcile is held; want running", started, status)
	}
	if d.applied(t, d.finishSequence(t, ended)) {
		t.Fatalf("the cursor is past the end of %s while its reconcile is held", ended)
	}
	resume()
	d.awaitApplied(t, ended)
}

// agent stop writes agent.changed, and the reader wakes the Goal reconciler
// on it: a pass runs at once and selects the Goal of another agent whose
// task was given to it without a signal, long before the minute's tick.
//
// The module test verifies exact scan order and exclusion of setup wakes.
func TestAgentStopWakesTheGoalReconcilerThroughItsEvent(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	d := startEndDaemon(t, newEndBase(t), &endSpawner{}, Options{})
	d.flexibleQueue(t)
	task := d.task(t, map[string]any{"queue": "FLEX", "title": "Unassigned"})
	d.worker(t, "worker")
	d.worker(t, "other")
	awaitChange := func(agent, reason string) {
		t.Helper()
		if !testutil.WaitFor(15*time.Second, func() bool {
			seq := countRows(t, d.p.DB(), `SELECT COALESCE(MAX(seq),0) FROM module_events
				WHERE type=? AND agent=? AND json_extract(data,'$.reason')=?`, modproto.EventAgentChanged, agent, reason)
			return seq > 0 && d.applied(t, seq)
		}) {
			t.Fatalf("the reader did not apply the %s event for %s", reason, agent)
		}
	}
	awaitChange("other", "start")
	// A sentinel letter shows the reconciler has already checked other.
	sentinel := d.task(t, map[string]any{"queue": "FLEX", "title": "Sentinel", "priority": "P0", "assignee": "worker"})
	d.awaitGoalLetter(t, "worker", "sentinel Goal", func(l goalLetter) bool { return strings.Contains(l.data, sentinel.Key) })
	if _, err := d.tasksDB.Exec(`UPDATE tasks SET assignee='agent:other' WHERE task_key=?`, task.Key); err != nil {
		t.Fatal(err)
	}
	if got := d.value(t, `SELECT current_goal_task_key FROM agents WHERE name = 'other'`); got != "" {
		t.Fatalf("other's Goal = %q before the stop", got)
	}
	if _, err := d.cl.Call("POST", "/api/agents/worker/stop", nil); err != nil {
		t.Fatal(err)
	}
	awaitChange("worker", "stop")
	if !testutil.WaitFor(15*time.Second, func() bool {
		return d.value(t, `SELECT current_goal_task_key FROM agents WHERE name = 'other'`) == task.Key
	}) {
		t.Fatal("no Goal pass ran after the stop")
	}
	if reasons := d.value(t, `SELECT group_concat(json_extract(data, '$.reason')) FROM module_events
		WHERE type = ? AND agent = 'worker'`, modproto.EventAgentChanged); !slices.Contains(strings.Split(reasons, ","), "stop") {
		t.Fatalf("agent.changed of worker = %q; want stop", reasons)
	}
}

// A removed recipient cannot be preloaded. Its pending end still advances
// the private cursor, and the guarded close leaves no retry.
func TestIterationEndAfterRecipientRemoval(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	base := newEndBase(t)
	withStore(t, paths.New(base).DB(), func(st *store.Store) {
		tx, err := st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		now := time.Now().UTC()
		data := map[string]any{"iteration": "gone-1", "focus_key": "T-1", "finished_at": store.FormatTime(now), "status": "done"}
		if err := modevents.AppendTx(tx, modproto.EventIterationFinished, "gone", data, now); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	})
	d := startEndDaemon(t, base, &endSpawner{}, Options{})
	d.awaitApplied(t, "gone-1")
	if pending := tasksValue(t, d.tasksDB, "SELECT COUNT(*) FROM task_mail_close_outbox"); pending != "0" {
		t.Fatalf("pending closes for removed recipient = %s", pending)
	}
}
