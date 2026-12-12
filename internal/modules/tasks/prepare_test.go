package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/workflowimage"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

// prepareAt is the clock of the task service and the mail, and the moment
// of every preparation in these tests.
var prepareAt = time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

// prepareAgent is the agent whose iterations the tests prepare.
const prepareAgent = "dev-1"

// demoWorkflow is the workflow of queue DEV: a pool status with
// instructions, outcomes with required artifacts and described checks, a
// status a script watches and one the customer owns.
const demoWorkflow = `schema_version: 1
name: demo
workflow_version: 0.1.0
initial_status: develop
artifacts:
  - name: plan
  - name: summary
statuses:
  - id: develop
    owner: { pool: devs }
    instructions: ./statuses/develop.md
    transitions:
      - on: ready
        to: review
        requires: [plan, summary]
      - on: check
        to: review
        requires: [summary]
        checks:
          - script: ./checks/ci.sh
            description: The CI suite passes.
          - script: ./checks/tree.sh
      - on: ask
        to: approval
  - id: review
    owner: script
    watch:
      script: ./checks/watch.sh
      every: 60s
    transitions:
      - { on: merged, to: done }
  - id: approval
    owner: customer
    transitions:
      - { on: approved, to: done }
  - id: done
    terminal: true
`

// bigWorkflow is the workflow of queue BIG: one pool status whose
// instructions file is longer than the Goal block shows.
const bigWorkflow = `schema_version: 1
name: big
workflow_version: 0.2.0
initial_status: work
statuses:
  - id: work
    owner: { pool: devs }
    instructions: ./statuses/work.md
    transitions:
      - { on: finish, to: done }
  - id: done
    terminal: true
`

// prepareDirectory accepts every agent and the customer.
type prepareDirectory struct{}

func (prepareDirectory) AgentExists(string) (bool, error)            { return true, nil }
func (prepareDirectory) InboxCap(string) (int, error)                { return 0, nil }
func (prepareDirectory) CustomerLogin() string                       { return "customer" }
func (prepareDirectory) PluginInstalled(string) (bool, error)        { return false, nil }
func (prepareDirectory) PluginReceivesMail(string) (bool, error)     { return false, nil }
func (prepareDirectory) GroupMembers(string) ([]string, bool, error) { return nil, false, nil }

// coreMail is the core's mail as the module reaches it through the module
// API: close and read calls answered by the mail service of the test's
// store. A call that arrives while the module holds the single write
// connection fails the test, as the ledger of internal/modules/tasks/tasks/budget_test.go
// does: the module API handler would need the same connection. With down
// set every call fails as a core that does not listen yet.
type coreMail struct {
	t  testing.TB
	db *sql.DB
	m  *mail.Mail

	mu     sync.Mutex
	down   bool
	closes int
	reads  int
}

func (c *coreMail) call(read bool) error {
	probe, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var one int
	if err := c.db.QueryRowContext(probe, `SELECT 1`).Scan(&one); err != nil {
		c.t.Errorf("the core was called while the database was held: %v", err)
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if read {
		c.reads++
	} else {
		c.closes++
	}
	if c.down {
		return modkit.ErrCoreNotReady
	}
	return nil
}

// newCoreMail is a coreMail over the mail of st.
func newCoreMail(t testing.TB, st *store.Store, clock func() time.Time) *coreMail {
	return &coreMail{t: t, db: st.DB, m: mail.New(st, clock, prepareDirectory{})}
}

func (c *coreMail) setDown(down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = down
}

// calls is the number of close and read calls so far.
func (c *coreMail) calls() (closes, reads int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes, c.reads
}

func (c *coreMail) SendMail(context.Context, modproto.MailSendRequest) (modproto.MailSendResponse, error) {
	return modproto.MailSendResponse{}, modkit.Error{Status: 400, Code: "bad_request", Msg: "the tests send no mail"}
}

func (c *coreMail) CloseMail(_ context.Context, req modproto.MailCloseRequest) (int, error) {
	if err := c.call(false); err != nil {
		return 0, err
	}
	kinds := req.Kinds
	if len(kinds) == 0 {
		for _, k := range mailKinds() {
			kinds = append(kinds, k.Kind)
		}
	}
	return c.m.CloseMatching(mail.Match{IDs: req.IDs, Kinds: kinds, To: req.To, Data: req.Data, Author: req.Author}, req.Note)
}

func (c *coreMail) Letters(_ context.Context, q modproto.MailLettersQuery) ([]modproto.Letter, error) {
	if err := c.call(true); err != nil {
		return nil, err
	}
	found, err := c.m.ListMatching(mail.Match{To: q.To, Kinds: q.Kinds, OpenOnly: q.State != "any", Newest: q.Newest, Limit: q.Limit})
	if err != nil {
		return nil, err
	}
	out := make([]modproto.Letter, 0, len(found))
	for _, l := range found {
		out = append(out, modproto.Letter{ID: l.ID, From: l.From, To: l.To, Kind: l.Kind, Data: l.Data, CreatedAt: l.CreatedAt})
	}
	return out, nil
}

func (c *coreMail) SetMailAddresses(context.Context, []string) error { return nil }
func (c *coreMail) AddMailAddress(context.Context, string) error     { return nil }
func (c *coreMail) MailPosition(context.Context) (int64, error)      { return 0, nil }

// prepareEnv is a real store with the real task service, Goal store,
// workflow image store and mail: queue DEV follows demoWorkflow, queue BIG
// bigWorkflow, and queue FLEX has no workflow; dev-1 is the only member of
// the pool devs of DEV and BIG.
type prepareEnv struct {
	st     *store.Store
	svc    *tasks.Service
	goals  *GoalStore
	images *workflowimage.Store
	mail   *mail.Mail
	core   *coreMail
	logs   *syncBuffer
	log    *slog.Logger
}

func newPrepareEnv(t testing.TB) *prepareEnv {
	t.Helper()
	st := storetest.Open(t)
	clock := func() time.Time { return prepareAt }
	e := &prepareEnv{st: st, svc: tasks.NewService(st.DB, "customer", clock), goals: NewGoalStore(st.DB, st.Reader()),
		images: &workflowimage.Store{Dir: filepath.Join(t.TempDir(), "workflows")}, logs: &syncBuffer{}}
	e.log = slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.core = newCoreMail(t, st, clock)
	e.mail = e.core.m
	e.svc.SetMailroom(e.core)
	e.svc.SetAgentSource(storetest.AgentSource(st.Reader()))
	for _, name := range []string{prepareAgent, "dev-2"} {
		if _, err := st.DB.Exec(`INSERT INTO agents(name, image_ref, image_digest, enabled, goal_enabled) VALUES (?, 'basic:latest', 'sha', 1, 1)`, name); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { makeTreeWritable(e.images.Dir) })
	e.publish(t, demoWorkflow, map[string]string{
		"statuses/develop.md": "Write the code.\nRun the tests.\n",
		"checks/ci.sh":        "#!/bin/sh\nexit 0\n", "checks/tree.sh": "#!/bin/sh\nexit 0\n", "checks/watch.sh": "#!/bin/sh\nexit 0\n",
	})
	// 70 lines of 1000 bytes: longer than the 64 KiB the Goal block shows.
	e.publish(t, bigWorkflow, map[string]string{"statuses/work.md": strings.Repeat(strings.Repeat("step ", 199)+"step\n", 70)})
	e.svc.SetWorkflowResolver(func(ref string) (string, error) {
		name, _, _ := strings.Cut(ref, ":")
		return e.images.Resolve(name, "latest")
	})
	ctx, customer := context.Background(), tasks.CustomerActor("customer")
	for queue, workflow := range map[string]string{"DEV": "demo", "BIG": "big", "FLEX": ""} {
		if _, err := e.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: queue, Name: queue}); err != nil {
			t.Fatal(err)
		}
		if workflow == "" {
			continue
		}
		if _, err := e.svc.RebindAgentPool(ctx, customer, queue, "devs", []string{prepareAgent}, 0, "pool-"+queue); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.SetQueueWorkflow(ctx, customer, queue, workflow+":latest", 0); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

// publish publishes a workflow image from its Workflowfile and files.
func (e *prepareEnv) publish(t testing.TB, workflowfileText string, files map[string]string) {
	t.Helper()
	src := t.TempDir()
	files["Workflowfile.yaml"] = workflowfileText
	for rel, content := range files {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file, err := workflowfile.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (&workflowimage.Registry{Store: e.images, DB: e.st.DB}).Publish(file, prepareAt); err != nil {
		t.Fatal(err)
	}
}

// task creates a task in queue with in and gives it key, so the golden texts
// do not depend on the random keys of the service.
func (e *prepareEnv) task(t testing.TB, key string, in tasks.CreateTaskInput) tasks.Task {
	t.Helper()
	in.Queue, _, _ = strings.Cut(key, "-")
	created, err := e.svc.CreateTask(context.Background(), tasks.CustomerActor("customer"), in)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE tasks SET task_key = ? WHERE id = ?`, key, created.ID)
	detail, err := e.svc.GetTask(context.Background(), tasks.CustomerActor("customer"), key)
	if err != nil {
		t.Fatal(err)
	}
	return detail.Task
}

// workflowTask creates a workflow task with key, held by dev-1.
func (e *prepareEnv) workflowTask(t testing.TB, key, title, description string) tasks.Task {
	t.Helper()
	task := e.task(t, key, tasks.CreateTaskInput{Title: title, Description: description})
	if task.Assignee != "agent:"+prepareAgent || task.WorkflowDigest == "" {
		t.Fatalf("workflow task = %#v; want one held by %s", task, prepareAgent)
	}
	return task
}

func (e *prepareEnv) exec(t testing.TB, query string, args ...any) {
	t.Helper()
	if _, err := e.st.DB.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// send sends a letter of kind about key ("" for no task) to dev-1.
func (e *prepareEnv) send(t testing.TB, kind, key string) mail.Letter {
	t.Helper()
	l := mail.Letter{From: "user:customer", To: "agent:" + prepareAgent, Kind: kind, Subject: kind + " " + key, Body: "about " + key}
	if key != "" {
		l.Data = map[string]any{"task_key": key}
	}
	out, err := e.mail.Send(l)
	if err != nil || len(out) != 1 {
		t.Fatalf("send %s: %v, %v", kind, out, err)
	}
	return out[0]
}

// open reports whether letter l is still open.
func (e *prepareEnv) open(t *testing.T, l mail.Letter) bool {
	t.Helper()
	got, _, err := e.mail.Show(l.To, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got.AnsweredAt == "" && got.DeadAt == ""
}

func prepareAgentView() modproto.AgentView {
	return modproto.AgentView{Name: prepareAgent, Enabled: true, Image: "basic:latest", GoalEnabled: true,
		GoalWaitCustomerTimeoutS: 300, GoalDeliveryCooldownS: 60}
}

// request is the iteration.prepare request of dev-1 with letters as its
// open letters, in that order. The letters of these tests carry a string
// data.task_key or none, so it is their focus key.
func request(letters ...mail.Letter) modproto.IterationPrepareRequest {
	req := modproto.IterationPrepareRequest{Agent: prepareAgent, Iteration: "it-1", At: prepareAt, LettersKnown: true, AgentConfig: prepareAgentView()}
	for _, l := range letters {
		key, _ := l.Data["task_key"].(string)
		req.Letters = append(req.Letters, modproto.IterationLetter{ID: l.ID, Kind: l.Kind, From: l.From, FocusKey: key, Data: l.Data})
	}
	return req
}

// preparer is the Preparer the daemon builds, over the env's services.
func (e *prepareEnv) preparer() *Preparer {
	return &Preparer{Goals: e.goals, Tasks: e.svc, Workflow: e.images, Log: e.log}
}

func (e *prepareEnv) prepare(t *testing.T, req modproto.IterationPrepareRequest) modproto.IterationPrepareResponse {
	t.Helper()
	resp, err := e.preparer().Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// staleLetterOf gives dev-1 the Goal FLEX-goal and a task.assigned notice
// about FLEX-old, a task of dev-1 that is done: a stale notice.
func staleLetterOf(t *testing.T, e *prepareEnv) mail.Letter {
	t.Helper()
	flexibleGoal(t, e)
	e.task(t, "FLEX-old", tasks.CreateTaskInput{Title: "old", Assignee: prepareAgent})
	e.exec(t, `UPDATE tasks SET status = 'done' WHERE task_key = 'FLEX-old'`)
	return e.send(t, "task.assigned", "FLEX-old")
}

// A letter the stale close closed is not counted in the choice: the Goal
// keeps the iteration. The close reaches the core with no connection held.
func TestPrepareDoesNotCountALetterTheCloseClosed(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	stale := staleLetterOf(t, e)
	resp := e.prepare(t, request(stale))
	if resp.Focus.Key != "FLEX-goal" || !resp.LettersByFocus {
		t.Fatalf("focus %+v, letters by focus %v; want FLEX-goal, true", resp.Focus, resp.LettersByFocus)
	}
	if closes, _ := e.core.calls(); closes != 1 || e.open(t, stale) {
		t.Fatalf("close calls %d, stale letter open %v; want 1, false", closes, e.open(t, stale))
	}
}

// Review Focus 5: before the daemon's socket serves the module API the close
// cannot reach the core. The hook still answers, the unclosed letter stays
// in the choice, and the failure is one Debug line, no Warn.
func TestPrepareKeepsTheLettersWhenTheCoreIsUnreachable(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	stale := staleLetterOf(t, e)
	e.core.setDown(true)
	resp := e.prepare(t, request(stale))
	if resp.Focus != (modproto.IterationFocus{Key: "FLEX-old", Mode: modproto.ModeRequest}) || !resp.LettersByFocus {
		t.Fatalf("focus %+v, letters by focus %v; want the stale letter's task", resp.Focus, resp.LettersByFocus)
	}
	if !e.open(t, stale) {
		t.Fatal("the stale letter was closed")
	}
	logs := e.logs.String()
	if n := strings.Count(logs, "level=DEBUG msg=\"close stale task letters\""); n != 1 || strings.Contains(logs, "level=WARN") {
		t.Fatalf("logs = %s; want one Debug line of the close and no Warn", logs)
	}
}

// A Goal that cannot be read fails the preparation with the wording the
// loop's error had.
func TestPrepareFailsWhenTheGoalCannotBeRead(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	req := request()
	req.Agent = "ghost"
	_, err := e.preparer().Prepare(context.Background(), req)
	if err == nil || !strings.HasPrefix(err.Error(), "read current agent goal: ") || !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("err = %v; want read current agent goal: %v", err, sql.ErrNoRows)
	}
}

// A snapshot with an empty Name is not a snapshot of req.Agent at all: it
// fails closed as no row, exactly like a mismatched name, and cannot clear
// the owned Goal the way a substituted zero view (Goal disabled) would.
func TestPrepareFailsOnAnEmptyAgentSnapshot(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	flexibleGoal(t, e)
	if goal, ok, err := e.goals.Current(context.Background(), prepareAgentView(), prepareAt); err != nil || !ok || goal.Key != "FLEX-goal" {
		t.Fatalf("Goal = %q, %v, %v; want FLEX-goal selected", goal.Key, ok, err)
	}
	req := request()
	req.AgentConfig = modproto.AgentView{}
	_, err := e.preparer().Prepare(context.Background(), req)
	if err == nil || !strings.HasPrefix(err.Error(), "read current agent goal: ") || !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("err = %v; want read current agent goal: %v", err, sql.ErrNoRows)
	}
	var key string
	if err := e.st.DB.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = ?`, prepareAgent).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != "FLEX-goal" {
		t.Fatalf("owned Goal = %q; want FLEX-goal untouched by the empty snapshot", key)
	}
}

// failingCandidate is the Goal store whose Candidate fails.
type failingCandidate struct{ GoalSource }

func (failingCandidate) Candidate(context.Context, modproto.AgentView, string, time.Time) (tasks.Task, bool, error) {
	return tasks.Task{}, false, errors.New("candidate read failed")
}

// A Candidate error is logged at Warn and the iteration is a request
// iteration about the letter task.
func TestPrepareMakesALetterTaskOnlyWhenTheCandidateFails(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	e.task(t, "FLEX-next", tasks.CreateTaskInput{Title: "next", Assignee: prepareAgent})
	p := e.preparer()
	p.Goals = failingCandidate{GoalSource: emptyGoal{e.goals}}
	resp, err := p.Prepare(context.Background(), request(e.send(t, "task.assigned", "FLEX-next")))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Focus != (modproto.IterationFocus{Key: "FLEX-next", Mode: modproto.ModeRequest}) ||
		!strings.HasPrefix(resp.Slots[modproto.SlotGoal], "No goal selected for this iteration. Letters of this iteration are about task `FLEX-next`.") {
		t.Fatalf("answer = %+v; want a request iteration about FLEX-next", resp)
	}
	if logs := e.logs.String(); !strings.Contains(logs, "level=WARN msg=\"read letter task as a goal\"") || !strings.Contains(logs, "candidate read failed") {
		t.Fatalf("logs = %s", logs)
	}
}

// emptyGoal is a Goal store whose agent has no Goal, so that a letter task
// assigned to the agent is not selected as one by the reconcile.
type emptyGoal struct{ GoalSource }

func (emptyGoal) Current(context.Context, modproto.AgentView, time.Time) (tasks.Task, bool, error) {
	return tasks.Task{}, false, nil
}

// countingGoals counts the calls of Current.
type countingProjection struct {
	mu     sync.Mutex
	agents []string
}

func (p *countingProjection) Enqueue(agent string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.agents = append(p.agents, agent)
}

func (p *countingProjection) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.agents)
}

type countingGoals struct {
	GoalSource
	mu      sync.Mutex
	current int
}

func (g *countingGoals) Current(ctx context.Context, view modproto.AgentView, now time.Time) (tasks.Task, bool, error) {
	g.mu.Lock()
	g.current++
	g.mu.Unlock()
	return g.GoalSource.Current(ctx, view, now)
}

// snapshot is the state a dry run must leave as it is: the agents row, the
// mail and the task events.
func (e *prepareEnv) snapshot(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT name || ':' || current_goal_task_key FROM agents ORDER BY name`,
		`SELECT agent || ':' || current_task_key || ':' || last_delivery_at FROM task_agent_goals ORDER BY agent`,
		`SELECT id || ':' || answered_at || ':' || close_note FROM mail ORDER BY id`,
		`SELECT COUNT(*) FROM task_events`,
	} {
		rows, err := e.st.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			b.WriteString(s + "\n")
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return b.String()
}

// A dry run previews the Goal and calls neither Current nor the core; it
// writes nothing. Its slots are those of a preparation of the same Goal.
func TestPrepareDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	staleLetterOf(t, e)
	e.task(t, "FLEX-next", tasks.CreateTaskInput{Title: "next", Assignee: prepareAgent, Priority: tasks.PriorityP2})
	if goal, _, err := e.goals.Current(context.Background(), prepareAgentView(), prepareAt); err != nil || goal.Key != "FLEX-goal" {
		t.Fatalf("Goal = %q, %v", goal.Key, err)
	}
	e.exec(t, `UPDATE tasks SET status = 'done' WHERE task_key = 'FLEX-goal'`)
	projection := &countingProjection{}
	e.goals.SetProjectionSink(projection)
	before := e.snapshot(t)

	goals := &countingGoals{GoalSource: e.goals}
	p := e.preparer()
	p.Goals = goals
	drains := 0
	p.Drain = func(context.Context) error { drains++; return nil }
	dry, err := p.Prepare(context.Background(), modproto.IterationPrepareRequest{Agent: prepareAgent, At: prepareAt, DryRun: true, AgentConfig: prepareAgentView()})
	if err != nil {
		t.Fatal(err)
	}
	if drains != 0 {
		t.Fatalf("drains = %d; a dry run reads no event", drains)
	}
	if dry.Focus != (modproto.IterationFocus{Key: "FLEX-next", Mode: "flexible"}) || dry.LettersByFocus || dry.Labels != (modproto.IterationLabels{}) {
		t.Fatalf("dry answer = %+v; want FLEX-next, no letters by focus, no labels", dry)
	}
	closes, reads := e.core.calls()
	if goals.current != 0 || closes != 0 || reads != 0 || projection.count() != 0 {
		t.Fatalf("Current calls %d, core closes %d, reads %d, enqueues %d; want none", goals.current, closes, reads, projection.count())
	}
	if after := e.snapshot(t); after != before {
		t.Fatalf("the dry run wrote:\nbefore\n%s\nafter\n%s", before, after)
	}
	if real := e.prepare(t, request()); real.Focus != dry.Focus || !reflect.DeepEqual(real.Slots, dry.Slots) {
		t.Fatalf("slots of the dry run differ from the preparation's:\n%+v\n%+v", dry, real)
	}
}

type offlineAgentSource struct{ reads int }

func (s *offlineAgentSource) Agents(context.Context) ([]modproto.AgentView, error) {
	s.reads++
	return nil, modkit.ErrCoreNotReady
}

func (s *offlineAgentSource) Groups(context.Context) ([]modproto.GroupView, error) {
	s.reads++
	return nil, modkit.ErrCoreNotReady
}

func TestPrepareDryRunWorkflowOffline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		ask  bool
		want string
	}{
		{"working", false, "Write the code.\nRun the tests.\n\nEnd of status instructions."},
		{"waiting", true, "Your question to the customer is open. Wait for the customer's answer before you work on this task again."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newPrepareEnv(t)
			task := e.workflowTask(t, "DEV-work", "Add login", "Build the login form.")
			if tc.ask {
				askCustomer(t, e, task.Key)
			}
			req := request()
			req.DryRun, req.Iteration, req.LettersKnown = true, "", false
			p := e.preparer()
			p.Drain = func(context.Context) error { t.Error("preview drained events"); return nil }
			before := e.snapshot(t)
			closes, reads := e.core.calls()
			want, err := p.Prepare(t.Context(), req)
			if err != nil || want.Focus.Key != task.Key || want.Labels != (modproto.IterationLabels{}) ||
				!strings.Contains(want.Slots[modproto.SlotGoal], "### Status instructions\n\n"+tc.want+"\n\n") {
				t.Fatalf("workflow preview = %+v, %v", want, err)
			}
			if tc.ask && strings.Contains(want.Slots[modproto.SlotGoal], "Write the code.") {
				t.Fatal("waiting preview included work instructions")
			}
			source := &offlineAgentSource{}
			e.svc.SetAgentSource(source)
			got, err := p.Prepare(t.Context(), req)
			if source.reads != 0 {
				t.Errorf("agent source reads = %d, want none", source.reads)
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("offline preview = %+v, %v; want %+v", got, err, want)
			}
			if c, r := e.core.calls(); c != closes || r != reads {
				t.Errorf("preview called core mail: %d closes, %d reads", c-closes, r-reads)
			}
			if after := e.snapshot(t); after != before {
				t.Errorf("preview wrote:\nbefore\n%s\nafter\n%s", before, after)
			}
		})
	}
}

func TestPrepareDryRunRejectsMissingOrMismatchedAgent(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	e.workflowTask(t, "DEV-work", "Add login", "Build the login form.")
	req := request()
	req.DryRun = true
	for _, name := range []string{"", "dev-2"} {
		req.AgentConfig.Name = name
		if _, err := e.preparer().Prepare(t.Context(), req); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("agent_config name %q: got %v, want no rows", name, err)
		}
	}
}

// When the core could not read the letters, the Goal keeps the iteration and
// every letter is rendered.
func TestPrepareWithoutTheLettersKeepsTheGoal(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	flexibleGoal(t, e)
	req := request(e.send(t, "", "FLEX-other"))
	req.LettersKnown = false
	resp := e.prepare(t, req)
	if resp.Focus.Key != "FLEX-goal" || resp.LettersByFocus {
		t.Fatalf("focus %+v, letters by focus %v; want FLEX-goal, false", resp.Focus, resp.LettersByFocus)
	}
}

// Tidy closes the agent's stale notices and counts them.
func TestTidyClosesTheStaleNotices(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	stale := staleLetterOf(t, e)
	resp, err := e.preparer().Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent})
	if err != nil || resp.Closed != 1 || e.open(t, stale) {
		t.Fatalf("tidy = %+v, %v, letter open %v; want 1 closed", resp, err, e.open(t, stale))
	}
}

// Tidy that cannot reach the core (at startup, before the module API serves)
// logs at Debug, as the stale close of a preparation does, and answers
// nothing closed without an error.
func TestTidyWhenTheCoreIsUnreachable(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	stale := staleLetterOf(t, e)
	e.core.setDown(true)
	resp, err := e.preparer().Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent})
	if err != nil || resp.Closed != 0 || !e.open(t, stale) {
		t.Fatalf("tidy = %+v, %v, letter open %v; want nothing closed and no error", resp, err, e.open(t, stale))
	}
	logs := e.logs.String()
	if n := strings.Count(logs, "level=DEBUG msg=\"close stale task letters\""); n != 1 || strings.Contains(logs, "level=WARN") {
		t.Fatalf("logs = %s; want one Debug line of the close and no Warn", logs)
	}
}

// Another failure of Tidy is its error.
func TestTidyReturnsOtherErrors(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	p := e.preparer()
	p.Tasks = failingTidy{e.svc}
	if _, err := p.Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent}); err == nil || !strings.Contains(err.Error(), "tidy failed") {
		t.Fatalf("tidy err = %v; want the close's error", err)
	}
}

// failingTidy is the task service whose CloseStaleTaskLetters fails with an
// error that is not about the core being unreachable.
type failingTidy struct{ *tasks.Service }

func (failingTidy) CloseStaleTaskLetters(context.Context, string) (int, error) {
	return 0, errors.New("tidy failed")
}

// callOrder records the calls of a preparation or a tidy, in order.
type callOrder struct {
	mu    sync.Mutex
	calls []string
}

func (o *callOrder) add(call string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls = append(o.calls, call)
}

func (o *callOrder) list() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.calls, ",")
}

// orderedGoals records the Goal reconcile (Current).
type orderedGoals struct {
	GoalSource
	o *callOrder
}

func (g orderedGoals) Current(ctx context.Context, view modproto.AgentView, now time.Time) (tasks.Task, bool, error) {
	g.o.add("current")
	return g.GoalSource.Current(ctx, view, now)
}

// orderedTasks records the close of the stale letters of mail.tidy.
type orderedTasks struct {
	*tasks.Service
	o *callOrder
}

func (s orderedTasks) CloseStaleTaskLetters(ctx context.Context, agent string) (int, error) {
	s.o.add("close stale")
	return s.Service.CloseStaleTaskLetters(ctx, agent)
}

// drainCases are the answers of Drain and the log line each gives.
var drainCases = []struct {
	name    string
	err     error
	wantLog string
}{
	{"drained", nil, ""},
	{"unreachable", fmt.Errorf("read the events: %w", modkit.ErrCoreNotReady), "level=DEBUG msg=\"drain iteration events\""},
	{"refused", errors.New("core answered 500"), "level=WARN msg=\"drain iteration events\""},
}

// orderedPreparer is the env's Preparer with the calls recorded and a Drain
// that answers err.
func orderedPreparer(e *prepareEnv, o *callOrder, err error) *Preparer {
	p := e.preparer()
	p.Goals = orderedGoals{GoalSource: e.goals, o: o}
	p.Tasks = orderedTasks{Service: e.svc, o: o}
	p.Drain = func(context.Context) error {
		o.add("drain")
		return err
	}
	return p
}

// assertDrainLog checks the log holds the drain's line once, or none.
func assertDrainLog(t *testing.T, logs, want string) {
	t.Helper()
	if want == "" {
		if strings.Contains(logs, "drain iteration events") {
			t.Fatalf("logs = %s; want no drain line", logs)
		}
		return
	}
	if strings.Count(logs, "drain iteration events") != 1 || !strings.Contains(logs, want) {
		t.Fatalf("logs = %s; want %s once", logs, want)
	}
}

// mail.tidy applies the pending iteration events before it closes the stale
// letters, so the end of the previous iteration is applied when the core
// reads the letters next. A failed drain is logged (Debug when the core is
// unreachable) and the answer is the same.
func TestTidyDrainsTheIterationEventsFirst(t *testing.T) {
	t.Parallel()
	for _, tc := range drainCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newPrepareEnv(t)
			stale := staleLetterOf(t, e)
			o := &callOrder{}
			resp, err := orderedPreparer(e, o, tc.err).Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent})
			if err != nil || resp.Closed != 1 || e.open(t, stale) {
				t.Fatalf("tidy = %+v, %v; want 1 closed", resp, err)
			}
			if got := o.list(); got != "drain,close stale" {
				t.Fatalf("calls = %s; want the drain before the close", got)
			}
			assertDrainLog(t, e.logs.String(), tc.wantLog)
		})
	}
}

// iteration.prepare applies the pending iteration events before the Goal
// reconcile. A failed drain is logged and the answer is the one without it.
func TestPrepareDrainsTheIterationEventsBeforeTheGoal(t *testing.T) {
	t.Parallel()
	base := newPrepareEnv(t)
	flexibleGoal(t, base)
	want := base.prepare(t, request())
	for _, tc := range drainCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newPrepareEnv(t)
			flexibleGoal(t, e)
			o := &callOrder{}
			resp, err := orderedPreparer(e, o, tc.err).Prepare(context.Background(), request())
			if err != nil || !reflect.DeepEqual(resp, want) {
				t.Fatalf("prepare = %+v, %v; want %+v", resp, err, want)
			}
			if got := o.list(); got != "drain,current" {
				t.Fatalf("calls = %s; want the drain before the Goal reconcile", got)
			}
			assertDrainLog(t, e.logs.String(), tc.wantLog)
		})
	}
}

// blockingDrain is a Drain that waits, as the reader does behind a slow
// Goal reconcile, until its context ends.
type blockingDrain struct {
	mu     sync.Mutex
	waited time.Duration
}

func (b *blockingDrain) drain(ctx context.Context) error {
	start := time.Now()
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
	b.mu.Lock()
	b.waited = time.Since(start)
	b.mu.Unlock()
	return fmt.Errorf("wait for the iteration events reader: %w", ctx.Err())
}

// A drain past its own deadline is logged once at Warn, and mail.tidy and
// iteration.prepare answer as they would without it.
func TestADrainPastItsDeadlineIsLoggedAndTheAnswerGoesOn(t *testing.T) {
	t.Parallel()
	base := newPrepareEnv(t)
	flexibleGoal(t, base)
	want := base.prepare(t, request())
	for _, name := range []string{"tidy", "prepare"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newPrepareEnv(t)
			b := &blockingDrain{}
			p := e.preparer()
			p.Drain, p.drainTimeout = b.drain, 20*time.Millisecond
			if name == "tidy" {
				stale := staleLetterOf(t, e)
				if resp, err := p.Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent}); err != nil ||
					resp.Closed != 1 || e.open(t, stale) {
					t.Fatalf("tidy = %+v, %v; want 1 closed", resp, err)
				}
			} else {
				flexibleGoal(t, e)
				if resp, err := p.Prepare(context.Background(), request()); err != nil || !reflect.DeepEqual(resp, want) {
					t.Fatalf("prepare = %+v, %v; want %+v", resp, err, want)
				}
			}
			b.mu.Lock()
			waited := b.waited
			b.mu.Unlock()
			if waited > 5*time.Second {
				t.Fatalf("the drain waited %s; want its deadline", waited)
			}
			assertDrainLog(t, e.logs.String(), "level=WARN msg=\"drain iteration events\"")
		})
	}
}

// A drain that is itself the applier and is held in the Goal reconcile of an
// end (Completed) past its deadline does not hold mail.tidy or
// iteration.prepare: they answer as without the drain and log one Warn; the
// end is applied in the background once Completed returns.
func TestADrainHeldInCompletedDoesNotHoldTheAnswer(t *testing.T) {
	t.Parallel()
	base := newPrepareEnv(t)
	flexibleGoal(t, base)
	want := base.prepare(t, request())
	for _, name := range []string{"tidy", "prepare"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newPrepareEnv(t)
			core := &scriptedEvents{}
			core.add(finished("dev-2", "it-1", "", "completed"))
			cursor := newMemCursor()
			r := &iterationRecorder{}
			reader, _ := r.reader(core, cursor)
			_, release := holdCompleted(r, reader)
			defer close(release)
			p := e.preparer()
			p.Drain, p.drainTimeout = reader.Drain, 30*time.Millisecond
			var stale mail.Letter
			if name == "tidy" {
				stale = staleLetterOf(t, e)
			} else {
				flexibleGoal(t, e)
			}
			answered := make(chan error, 1)
			go func() {
				if name == "tidy" {
					resp, err := p.Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent})
					if err == nil && resp.Closed != 1 {
						err = fmt.Errorf("tidy = %+v; want 1 closed", resp)
					}
					answered <- err
					return
				}
				resp, err := p.Prepare(context.Background(), request())
				if err == nil && !reflect.DeepEqual(resp, want) {
					err = fmt.Errorf("prepare = %+v; want %+v", resp, want)
				}
				answered <- err
			}()
			select {
			case err := <-answered:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s waited for the held Goal reconcile", name)
			}
			if name == "tidy" && e.open(t, stale) {
				t.Fatal("the stale letter is still open")
			}
			assertDrainLog(t, e.logs.String(), "level=WARN msg=\"drain iteration events\"")
			if seq, _ := cursor.state(); seq != 0 {
				t.Fatalf("cursor = %d; want the held end not applied yet", seq)
			}
		})
	}
}

// Each drain gets its own deadline, drainTimeout by default, inside the
// request's.
func TestADrainHasItsOwnDeadline(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	var deadline time.Time
	p := e.preparer()
	p.Drain = func(ctx context.Context) error {
		deadline, _ = ctx.Deadline()
		return nil
	}
	start := time.Now()
	if _, err := p.Tidy(context.Background(), modproto.MailTidyRequest{Agent: prepareAgent}); err != nil {
		t.Fatal(err)
	}
	if deadline.Before(start) || deadline.After(time.Now().Add(drainTimeout)) {
		t.Fatalf("drain deadline %s; want within %s of the call", deadline, drainTimeout)
	}
	if drainTimeout != 5*time.Second {
		t.Fatalf("drainTimeout = %s; want 5s, half of the mail.tidy limit", drainTimeout)
	}
}
