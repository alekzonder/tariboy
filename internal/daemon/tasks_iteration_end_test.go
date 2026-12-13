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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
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

// holdReader keeps the background reader of the iteration events from
// starting: only the drains of mail.tidy and iteration.prepare apply them.
func holdReader(ctx context.Context) { <-ctx.Done() }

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
	d.moduleDaemon = startModuleDaemon(t, base, "", opts)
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
	return d.value(t, `SELECT v.idle_iterations || ':' || v.idle_last_iteration FROM task_status_visits v
		JOIN tasks t ON t.id = v.task_id WHERE t.task_key = ? AND v.left_at = ''`, key)
}

// newWorkflowBase is newEndBase with the agent worker and the queue DEV,
// bound to a workflow whose status develop the pool devs (worker) owns and
// which pauses a task after idle iterations in a row without a transition
// request. A daemon creates the agent and stops; the workflow is written to
// the database before the next daemon starts.
func newWorkflowBase(t *testing.T, idle int) string {
	t.Helper()
	base := newEndBase(t)
	d := startEndDaemon(t, base, &endSpawner{}, Options{})
	d.loopAgent(t, "worker")
	d.stop()
	seedIdleWorkflow(t, paths.New(base).DB(), idle)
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

// seedIdleWorkflow writes the workflow of newWorkflowBase.
func seedIdleWorkflow(t *testing.T, db string, idle int) {
	t.Helper()
	def := workflowfile.File{SchemaVersion: 1, Name: "idle", WorkflowVersion: "0.1.0", InitialStatus: "develop",
		Limits: &workflowfile.Limits{IdleIterations: &idle},
		Statuses: []workflowfile.Status{
			{ID: "develop", Owner: workflowfile.Owner{Kind: workflowfile.OwnerPool, Pool: "devs"}, Instructions: "Work.",
				Transitions: []workflowfile.Transition{{On: "ready", To: "done"}}},
			{ID: "done", Terminal: true},
		}}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	manifest, err := json.Marshal(workflowimage.Manifest{SchemaVersion: 1, Name: def.Name, Version: def.WorkflowVersion,
		Digest: digest, BuiltAt: "2026-12-01T00:00:00Z", Definition: def})
	if err != nil {
		t.Fatal(err)
	}
	withStore(t, db, func(st *store.Store) {
		if _, err := st.DB.Exec(`INSERT INTO task_workflow_images(digest, name, version, manifest, built_at)
			VALUES (?, ?, ?, ?, ?)`, digest, def.Name, def.WorkflowVersion, string(manifest), "2026-12-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		svc := tasks.NewService(st.DB, tasks.DefaultCustomerLogin, time.Now)
		svc.SetAgentSource(storetest.AgentSource(st.Reader()))
		svc.SetWorkflowResolver(func(string) (string, error) { return digest, nil })
		customer := tasks.CustomerActor(tasks.DefaultCustomerLogin)
		if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "DEV", Name: "Dev"}); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.RebindAgentPool(ctx, customer, "DEV", "devs", []string{"worker"}, 0, "pool-DEV"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SetQueueWorkflow(ctx, customer, "DEV", "idle:0.1.0", 0); err != nil {
			t.Fatal(err)
		}
	})
}

// workflowTask starts worker and creates a task in DEV, which the dispatcher
// gives to worker; it returns the task once worker holds it.
func (d *endDaemon) workflowTask(t *testing.T, worker string) tasks.Task {
	t.Helper()
	if _, err := d.cl.Call("POST", "/api/agents/"+worker+"/start", nil); err != nil {
		t.Fatal(err)
	}
	task := d.task(t, map[string]any{"queue": "DEV", "title": "Build it"})
	if !testutil.WaitFor(20*time.Second, func() bool {
		return d.value(t, `SELECT assignee FROM tasks WHERE task_key = ?`, task.Key) == "agent:"+worker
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
	// The Goal letter of the end is not held back by the delivery cooldown.
	sp.steps = []spawnStep{{end: spawnDone, before: func(string) {
		withStore(t, paths.New(base).DB(), func(st *store.Store) {
			if _, err := st.DB.Exec(`INSERT INTO task_agent_goals(agent, last_delivery_at) VALUES ('worker', '2000-01-01T00:00:00.000000000Z')
				ON CONFLICT(agent) DO UPDATE SET last_delivery_at = excluded.last_delivery_at`); err != nil {
				t.Error(err)
			}
		})
	}}}
	d := startEndDaemon(t, base, sp, Options{})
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
	d := startEndDaemon(t, base, sp, Options{beforeIterationEvents: holdReader})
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
	if reason := d.value(t, `SELECT workflow_paused_reason FROM tasks WHERE task_key = ?`, task.Key); reason != tasks.PauseIdleIterations {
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
	d := startEndDaemon(t, newEndBase(t), sp, Options{beforeIterationEvents: holdReader})
	d.flexibleQueue(t)
	d.worker(t, "worker")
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
	if reason := d.value(t, `SELECT workflow_paused_reason FROM tasks WHERE task_key = ?`, task.Key); reason != "" {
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
	unreachable := func(context.Context) error { return modkit.ErrCoreNotReady }
	d := startEndDaemon(t, base, sp, Options{beforeIterationEvents: holdReader, beforeDrain: unreachable})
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
	saved := `SELECT CASE WHEN c.seq >= e.seq THEN 'saved' ELSE 'behind' END FROM task_event_cursor c, module_events e
		WHERE c.name = 'iteration' AND e.type = ? AND json_extract(e.data, '$.iteration') = ?`
	if !testutil.WaitFor(10*time.Second, func() bool {
		return again.value(t, saved, modproto.EventIterationFinished, first) == "saved"
	}) {
		t.Fatalf("the cursor of the reader is %q the event of %s", again.value(t, saved, modproto.EventIterationFinished, first), first)
	}
	if got := again.visit(t, task.Key); got != "1:"+first {
		t.Fatalf("visit = %q; the end counts once", got)
	}
}

// Review F1: agent b's end is applied by the drain of agent a's
// iteration.prepare, and the Goal reconcile of that end (Completed) is held.
// The drain returns at its deadline and a's iteration starts instead of
// failing at the preparation's limit; once the reconcile is released, b's end
// is applied once and the cursor moves past it. The background reader is
// held, and every drain is refused until the core calls iteration.prepare
// for a, so the mail.tidy drains before it (whose own limit would end a held
// drain) apply nothing.
func TestAPreparationDoesNotWaitForTheGoalReconcileOfAnotherEnd(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	var refuse atomic.Bool
	refuse.Store(true)
	refused := func(context.Context) error {
		if refuse.Load() {
			return modkit.ErrCoreNotReady
		}
		return nil
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	var completed []string
	var enterOnce, releaseOnce sync.Once
	held := func(agent, iterationID string) {
		mu.Lock()
		completed = append(completed, agent+" "+iterationID)
		mu.Unlock()
		if agent == "b" {
			enterOnce.Do(func() { close(entered) })
			<-release
		}
	}
	sp := &endSpawner{steps: []spawnStep{{end: spawnNotDone}}}
	allow := func(req modproto.IterationPrepareRequest) {
		if req.Agent == "a" {
			refuse.Store(false)
		}
	}
	d := startEndDaemon(t, newEndBase(t), sp, Options{beforeIterationEvents: holdReader, beforeDrain: refused,
		beforePrepare: allow, beforeIterationCompleted: held})
	// Registered after the daemon's stop, so it runs first: the held
	// application ends before the reader's Run waits for it.
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	d.worker(t, "a")
	d.worker(t, "b")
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
	if status := d.value(t, `SELECT status FROM iterations WHERE id = ?`, started); status != "running" {
		t.Fatalf("a's iteration %s is %q while the reconcile is held; want running", started, status)
	}
	saved := `SELECT CASE WHEN c.seq >= e.seq THEN 'saved' ELSE 'behind' END FROM task_event_cursor c, module_events e
		WHERE c.name = 'iteration' AND e.type = ? AND json_extract(e.data, '$.iteration') = ?`
	if got := d.value(t, saved, modproto.EventIterationFinished, ended); got == "saved" {
		t.Fatalf("the cursor is past the end of %s while its reconcile is held", ended)
	}
	releaseOnce.Do(func() { close(release) })
	if !testutil.WaitFor(20*time.Second, func() bool {
		return d.value(t, saved, modproto.EventIterationFinished, ended) == "saved"
	}) {
		t.Fatalf("the end of %s was not saved after the release", ended)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := slices.Index(completed, "b "+ended); n < 0 || slices.Contains(completed[n+1:], "b "+ended) {
		t.Fatalf("Completed calls = %q; want the end of %s once", completed, ended)
	}
}

// agent stop writes agent.changed, and the reader wakes the Goal reconciler
// on it: a pass runs at once and selects the Goal of another agent whose
// task was given to it without a signal, long before the minute's tick.
//
// Block each full scan before it reads any agents. The startup scan holds
// all setup signals in the reconciler's single pending slot. Once the next
// scan consumes that slot, only the stop should wake another scan.
func TestAgentStopWakesTheGoalReconcilerThroughItsEvent(t *testing.T) {
	t.Setenv("TARIBOY_STUB_HARNESS", "/usr/bin/true")
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release) // Free a held scan even if setup fails.
	gate := func() {
		select {
		case entered <- struct{}{}:
			<-release
		case <-t.Context().Done():
		}
	}
	awaitPass := func(reason string) {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(15 * time.Second):
			t.Fatalf("no full Goal pass for %s", reason)
		}
	}
	d := startEndDaemon(t, newEndBase(t), &endSpawner{}, Options{beforeGoalReconcile: gate})
	awaitChange := func(agent, reason string) {
		t.Helper()
		if !testutil.WaitFor(15*time.Second, func() bool {
			return d.value(t, `SELECT COUNT(*) FROM module_events e JOIN task_event_cursor c
				ON c.name = 'iteration' AND c.seq >= e.seq
				WHERE e.type = ? AND e.agent = ? AND json_extract(e.data, '$.reason') = ?`,
				modproto.EventAgentChanged, agent, reason) != "0"
		}) {
			t.Fatalf("the reader did not apply the %s event for %s", reason, agent)
		}
	}

	awaitPass("startup")
	d.flexibleQueue(t)
	task := d.task(t, map[string]any{"queue": "FLEX", "title": "Unassigned"})
	sentinel := d.task(t, map[string]any{"queue": "FLEX", "title": "Sentinel", "priority": "P0"})
	d.worker(t, "worker")
	d.worker(t, "other")
	// Creating a task signals before returning. The reader signals each start
	// before saving its cursor, so the last start covers all setup wakes.
	awaitChange("other", "start")
	release <- struct{}{}

	// Assign the sentinel silently after startup. Its Goal letter proves
	// the setup pass already checked other (earlier in name order).
	awaitPass("setup")
	d.sql(t, `UPDATE tasks SET assignee = 'agent:worker' WHERE task_key = ?`, sentinel.Key)
	release <- struct{}{}
	d.awaitGoalLetter(t, "worker", "sentinel Goal", func(l goalLetter) bool {
		return strings.Contains(l.data, sentinel.Key)
	})
	d.sql(t, `UPDATE tasks SET assignee = 'agent:other' WHERE task_key = ?`, task.Key)
	if got := d.value(t, `SELECT current_goal_task_key FROM agents WHERE name = 'other'`); got != "" {
		t.Fatalf("other's Goal = %q before the stop", got)
	}
	select {
	case <-entered:
		t.Fatal("unexpected full Goal pass before the stop")
	default:
	}
	if _, err := d.cl.Call("POST", "/api/agents/worker/stop", nil); err != nil {
		t.Fatal(err)
	}
	awaitChange("worker", "stop")
	awaitPass("stop")
	release <- struct{}{}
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

// A removed recipient cannot be preloaded. Its pending end still completes
// once, and the guarded close finds no letters without leaving a retry.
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
	var completed atomic.Int32
	d := startEndDaemon(t, base, &endSpawner{}, Options{beforeIterationCompleted: func(agent, id string) {
		if agent == "gone" && id == "gone-1" {
			completed.Add(1)
		}
	}})
	if !testutil.WaitFor(10*time.Second, func() bool {
		return d.value(t, `SELECT COUNT(*) FROM task_event_cursor WHERE name='iteration' AND seq >=
			(SELECT seq FROM module_events WHERE agent='gone' AND type='iteration.finished')`) == "1"
	}) {
		t.Fatal("cursor did not advance past the removed recipient")
	}
	if completed.Load() != 1 || d.value(t, "SELECT COUNT(*) FROM task_mail_close_outbox") != "0" {
		t.Fatalf("completions %d, want one and no pending closes", completed.Load())
	}
}
