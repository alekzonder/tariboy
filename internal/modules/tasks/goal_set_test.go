package tasksmodule

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
)

var goalSetNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// callLog is the order of the calls a GoalSetter makes.
type callLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *callLog) add(call string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, call)
}

func (l *callLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.calls, ",")
}

// loggedReader is the task service, with each read logged.
type loggedReader struct {
	nativeTaskReader
	log *callLog
}

func (r loggedReader) GetTask(ctx context.Context, actor tasks.Actor, key string) (tasks.TaskDetail, error) {
	r.log.add("read " + actor.Principal + " " + key)
	return r.nativeTaskReader.GetTask(ctx, actor, key)
}

// loggedGoals is the Goal store, with each call logged; setErr fails Set.
type goalAgentReaderFunc func(context.Context, string) (modproto.AgentView, error)

func (f goalAgentReaderFunc) Agent(ctx context.Context, name string) (modproto.AgentView, error) {
	return f(ctx, name)
}

type loggedGoals struct {
	store  *GoalStore
	log    *callLog
	setErr error
}

func (g *loggedGoals) Check(ctx context.Context, view modproto.AgentView, key string, now time.Time) (tasks.Task, error) {
	g.log.add("check " + key)
	return g.store.Check(ctx, view, key, now)
}

func (g *loggedGoals) Set(ctx context.Context, view modproto.AgentView, key string, now time.Time) (tasks.Task, error) {
	g.log.add("set " + key)
	if g.setErr != nil {
		return tasks.Task{}, g.setErr
	}
	return g.store.Set(ctx, view, key, now)
}

// focusCore stands in for POST iterations/focus over one iteration with
// leases live leases: it keeps the lease labels and the focus key by the
// rule of the core (each set only when empty, the key only with exactly one
// lease) and logs each call.
type focusCore struct {
	mu       sync.Mutex
	log      *callLog
	leases   int
	labels   modproto.IterationLabels
	key      string
	requests []modproto.IterationFocusRequest
	setErr   error // the answer of a set
	clearErr error // the answer of a clear
}

func (c *focusCore) Focus(_ context.Context, req modproto.IterationFocusRequest) (modproto.IterationFocusResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests = append(c.requests, req)
	if req.Clear != nil {
		c.log.add("clear")
		if c.clearErr != nil {
			return modproto.IterationFocusResponse{}, c.clearErr
		}
		var cleared modproto.IterationFocusParts
		if req.Clear.Labels && c.labels != (modproto.IterationLabels{}) {
			c.labels, cleared.Labels = modproto.IterationLabels{}, true
		}
		if req.Clear.Key && c.key != "" {
			c.key, cleared.Key = "", true
		}
		return modproto.IterationFocusResponse{Set: cleared}, nil
	}
	c.log.add("focus " + req.Labels.TaskID + "/" + req.Labels.EpicID + " key " + req.Key)
	if c.setErr != nil {
		return modproto.IterationFocusResponse{}, c.setErr
	}
	if c.leases == 0 || (c.labels.TaskID != "" && c.labels != req.Labels) {
		return modproto.IterationFocusResponse{}, nil
	}
	var set modproto.IterationFocusParts
	if c.labels.TaskID == "" {
		c.labels, set.Labels = req.Labels, true
	}
	if c.leases == 1 && c.key == "" && req.Key != "" {
		c.key, set.Key = req.Key, true
	}
	return modproto.IterationFocusResponse{Leases: c.leases, Set: set}, nil
}

func (c *focusCore) state() (modproto.IterationLabels, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.labels, c.key
}

// The task service and Goal store share the private queue WQ. The core
// supplies the agent worker, and focusCore has one live lease.
type goalSetEnv struct {
	agents *sql.DB
	svc    *tasks.Service
	store  *GoalStore
	goals  *loggedGoals
	core   *focusCore
	log    *callLog
	logs   *bytes.Buffer
	setter *GoalSetter
}

func newGoalSetEnv(t *testing.T) *goalSetEnv {
	t.Helper()
	st := storetest.Open(t)
	private := taskstest.Open(t)
	if _, err := st.DB.Exec(`INSERT INTO agents(name, image_ref, image_digest, enabled, goal_enabled) VALUES ('worker', 'basic:latest', 'sha', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	svc := testService(private, st, func() time.Time { return goalSetNow })
	svc.SetMailroom(newCoreMail(t, st, private.DB, nil))
	if _, err := svc.CreateQueue(context.Background(), tasks.CustomerActor("customer"), tasks.CreateQueueInput{Prefix: "WQ", Name: "Work"}); err != nil {
		t.Fatal(err)
	}
	e := &goalSetEnv{agents: st.Reader(), svc: svc, store: NewGoalStore(private.DB, private.Reader()), log: &callLog{}, logs: &bytes.Buffer{}}
	e.goals = &loggedGoals{store: e.store, log: e.log}
	e.core = &focusCore{log: e.log, leases: 1}
	e.setter = &GoalSetter{Tasks: loggedReader{nativeTaskReader: svc, log: e.log}, Goals: e.goals, Focus: e.core.Focus,
		Agents: goalAgentReaderFunc(e.agentView), Now: func() time.Time { return goalSetNow },
		Log: slog.New(slog.NewTextHandler(e.logs, nil))}
	return e
}

// agentView reads worker's core row as the narrow AgentView a real core
// client would return. It does not log, so the call-order tests stay exact.
func (e *goalSetEnv) agentView(ctx context.Context, name string) (modproto.AgentView, error) {
	var view modproto.AgentView
	var revision uint64
	err := e.agents.QueryRowContext(ctx, `SELECT name, enabled, COALESCE("group", ''), image_ref, goal_enabled,
		goal_wait_customer_timeout_s, goal_delivery_cooldown_s, current_goal_task_key,
		last_goal_delivery_at, goal_config_revision FROM agents WHERE name = ?`, name).
		Scan(&view.Name, &view.Enabled, &view.Group, &view.Image, &view.GoalEnabled,
			&view.GoalWaitCustomerTimeoutS, &view.GoalDeliveryCooldownS, &view.CurrentGoalTaskKey,
			&view.LastGoalDeliveryAt, &revision)
	view.GoalConfigRevision = revision
	return view, err
}

// task creates a task assigned to worker.
func (e *goalSetEnv) task(t *testing.T, in tasks.CreateTaskInput) tasks.Task {
	t.Helper()
	in.Assignee = "worker"
	if in.Queue == "" && in.ParentKey == "" {
		in.Queue = "WQ"
	}
	task, err := e.svc.CreateTask(context.Background(), tasks.CustomerActor("customer"), in)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

// stored is the Tasks-owned Goal of worker, read without a reconcile. The
// core projection stays empty here: no ProjectionWorker runs in this env.
func (e *goalSetEnv) stored(t *testing.T) string {
	t.Helper()
	var key string
	err := e.store.read.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = 'worker'`).Scan(&key)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func (e *goalSetEnv) selectGoal(key string) (GoalSetResult, error) {
	return e.setter.Select(context.Background(), "worker", "worker-1", key)
}

// GoalSetter loads exactly one core view and uses that snapshot for Check and
// Set. A second read is deliberately poisoned so a reload would fail the call.
func TestGoalSetterUsesOneLoadedAgentView(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "snapshot"})
	reads := 0
	e.setter.Agents = goalAgentReaderFunc(func(context.Context, string) (modproto.AgentView, error) {
		reads++
		return modproto.AgentView{Name: "worker", Enabled: true, Image: "basic:latest", GoalEnabled: reads == 1,
			GoalWaitCustomerTimeoutS: 300, GoalDeliveryCooldownS: 60}, nil
	})
	if _, err := e.selectGoal(task.Key); err != nil {
		t.Fatalf("Select with one snapshot: %v", err)
	}
	if reads != 1 {
		t.Fatalf("Agent reads = %d; want one view shared by Check and Set", reads)
	}
}

// The calls run in the order of the design: the attribution reads, the
// check of the selection, the focus of the iteration, the Goal transaction.
// The answer names the root, the lease gets the labels and the key.
func TestGoalSetterRunsReadsCheckFocusSet(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	root := e.task(t, tasks.CreateTaskInput{Title: "root"})
	child := e.task(t, tasks.CreateTaskInput{ParentKey: root.Key, Title: "child"})
	got, err := e.selectGoal(" " + child.Key + " ")
	if err != nil {
		t.Fatal(err)
	}
	if want := (GoalSetResult{TaskID: child.Key, EpicID: root.Key, Updated: 1}); got != want {
		t.Fatalf("result = %+v; want %+v", got, want)
	}
	want := strings.Join([]string{
		"read agent:worker " + child.Key, "read user:customer " + root.Key, "read agent:worker " + root.Key,
		"check " + child.Key, "focus " + child.Key + "/" + root.Key + " key " + child.Key, "set " + child.Key,
	}, ",")
	if e.log.String() != want {
		t.Fatalf("calls = %s\nwant    %s", e.log, want)
	}
	req := e.core.requests[0]
	if req.Agent != "worker" || req.Iteration != "worker-1" || req.Clear != nil {
		t.Fatalf("focus request = %+v", req)
	}
	if goal := e.stored(t); goal != child.Key {
		t.Fatalf("stored Goal = %q; want %s", goal, child.Key)
	}
	if labels, key := e.core.state(); labels != (modproto.IterationLabels{TaskID: child.Key, EpicID: root.Key}) || key != child.Key {
		t.Fatalf("focus = %+v %q", labels, key)
	}
}

// Review Focus 4: the transaction fails after the focus set the labels and
// the key. The module takes back exactly those parts, the agent gets the
// transaction's error, and the labels, the key and the stored Goal are as
// before the call.
func TestGoalSetterTakesBackTheFocusWhenTheTransactionFails(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
	e.goals.setErr = errors.New("database is locked")
	if _, err := e.selectGoal(task.Key); !errors.Is(err, e.goals.setErr) {
		t.Fatalf("error = %v; want the transaction's", err)
	}
	if n := len(e.core.requests); n != 2 {
		t.Fatalf("focus calls = %d; want the set and the clear", n)
	}
	clear := e.core.requests[1]
	if clear.Clear == nil || *clear.Clear != (modproto.IterationFocusParts{Key: true, Labels: true}) ||
		clear.Agent != "worker" || clear.Iteration != "worker-1" {
		t.Fatalf("clear request = %+v", clear)
	}
	if labels, key := e.core.state(); labels != (modproto.IterationLabels{}) || key != "" {
		t.Fatalf("focus after the clear = %+v %q; want none", labels, key)
	}
	if goal := e.stored(t); goal != "" {
		t.Fatalf("stored Goal = %q; want none", goal)
	}
}

// The same Goal chosen again: the focus sets nothing (both parts are there),
// so a failed transaction takes nothing back.
func TestGoalSetterTakesBackNothingTheFocusDidNotSet(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
	if _, err := e.selectGoal(task.Key); err != nil {
		t.Fatal(err)
	}
	e.goals.setErr = errors.New("database is locked")
	if _, err := e.selectGoal(task.Key); !errors.Is(err, e.goals.setErr) {
		t.Fatalf("error = %v; want the transaction's", err)
	}
	for _, req := range e.core.requests {
		if req.Clear != nil {
			t.Fatalf("a clear was sent: %+v", req)
		}
	}
	if labels, key := e.core.state(); labels.TaskID != task.Key || key != task.Key {
		t.Fatalf("focus = %+v %q; want the Goal's", labels, key)
	}
	if goal := e.stored(t); goal != task.Key {
		t.Fatalf("stored Goal = %q; want %s", goal, task.Key)
	}
}

// A clear that fails leaves the agent with the transaction's error, and one
// Warn names the agent, the iteration and the task.
func TestGoalSetterLogsATakeBackThatFails(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
	e.goals.setErr = errors.New("database is locked")
	e.core.clearErr = modkit.ErrCoreNotReady
	if _, err := e.selectGoal(task.Key); !errors.Is(err, e.goals.setErr) {
		t.Fatalf("error = %v; want the transaction's", err)
	}
	logs := e.logs.String()
	if n := strings.Count(logs, "level=WARN"); n != 1 {
		t.Fatalf("logs = %s; want one Warn", logs)
	}
	for _, want := range []string{"agent=worker", "iteration=worker-1", "task=" + task.Key, `err="core is not ready"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("logs = %s; want %s", logs, want)
		}
	}
}

// The focus call itself fails (the core is unreachable): the route answers
// as the module's error mapper answers an unreachable core, and nothing is
// stored.
func TestGoalSetWhenTheCoreIsUnreachable(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
	e.core.setErr = modkit.ErrCoreNotReady
	var logs bytes.Buffer
	h := New(Config{Version: "0.200.0", GoalSet: e.setter, Log: slog.New(slog.NewTextHandler(&logs, nil))}).Handler()
	code, body := goalSetCall(h, "worker", "worker-1", keyJSON(task.Key))
	want := `{"error":{"code":"internal","message":"internal error, see daemon log"},"ok":false}`
	if code != http.StatusInternalServerError || body != want {
		t.Fatalf("answer = %d %s; want 500 %s", code, body, want)
	}
	if strings.Contains(e.log.String(), "set ") || e.stored(t) != "" {
		t.Fatalf("calls %s, stored Goal %q; want nothing stored", e.log, e.stored(t))
	}
	if !strings.Contains(logs.String(), `scope="agent worker POST /tools/goal/set"`) {
		t.Fatalf("logs = %s", logs.String())
	}
}

// A lease with other labels, or no live lease: goal_failed with the old
// text, no transaction, nothing set.
func TestGoalSetterRefusesATakenOrMissingLease(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		leases int
		labels modproto.IterationLabels
	}{
		{name: "other labels", leases: 1, labels: modproto.IterationLabels{TaskID: "LETTER-1", EpicID: "LETTER-1"}},
		{name: "no live lease", leases: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newGoalSetEnv(t)
			task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
			e.core.leases, e.core.labels = tc.leases, tc.labels
			_, err := e.selectGoal(task.Key)
			var me modkit.Error
			if !errors.As(err, &me) || me.Status != http.StatusBadRequest || me.Code != "goal_failed" ||
				me.Msg != "current iteration already has a goal or no live proxy lease" {
				t.Fatalf("error = %#v", err)
			}
			if strings.Contains(e.log.String(), "set ") || strings.Contains(e.log.String(), "clear") {
				t.Fatalf("calls = %s; want no transaction and no clear", e.log)
			}
			if labels, key := e.core.state(); labels != tc.labels || key != "" || e.stored(t) != "" {
				t.Fatalf("focus %+v %q, stored %q; want as before", labels, key, e.stored(t))
			}
		})
	}
}

// More than one live lease: the labels were set on them but the selection is
// refused, so the module takes them back.
func TestGoalSetterTakesBackTheLabelsOfSeveralLeases(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
	e.core.leases = 2
	if _, err := e.selectGoal(task.Key); err == nil || !strings.Contains(err.Error(), "no live proxy lease") {
		t.Fatalf("error = %v; want goal_failed", err)
	}
	if labels, key := e.core.state(); labels != (modproto.IterationLabels{}) || key != "" || e.stored(t) != "" {
		t.Fatalf("focus %+v %q, stored %q; want none", labels, key, e.stored(t))
	}
	if !strings.HasSuffix(e.log.String(), ",clear") || strings.Contains(e.log.String(), "set ") {
		t.Fatalf("calls = %s; want a clear last and no transaction", e.log)
	}
}

// A refusal of the check is answered before the core is called.
func TestGoalSetterChecksBeforeTheFocus(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	first := e.task(t, tasks.CreateTaskInput{Title: "first"})
	second := e.task(t, tasks.CreateTaskInput{Title: "second"})
	view, err := e.agentView(context.Background(), "worker")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Set(context.Background(), view, first.Key, goalSetNow); err != nil {
		t.Fatal(err)
	}
	_, err = e.selectGoal(second.Key)
	if tasks.ErrorCode(err) != "goal_failed" || !strings.Contains(err.Error(), "goal is already set to "+first.Key) {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(e.log.String(), "focus") || e.stored(t) != first.Key {
		t.Fatalf("calls %s, stored %q", e.log, e.stored(t))
	}
}

// A former workflow holder reads its task but does not take it as a Goal:
// not_found, before the check.
func TestGoalSetterRefusesATaskReadOnlyAsAFormerHolder(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	former, err := e.svc.CreateTask(context.Background(), tasks.CustomerActor("customer"), tasks.CreateTaskInput{Queue: "WQ", Title: "former"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.db.Exec(`INSERT INTO task_workflow_holders(task_id, pool, agent, dispatched_at) VALUES (?, 'devs', 'worker', 'now')`, former.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.selectGoal(former.Key)
	if tasks.ErrorCode(err) != "not_found" || strings.Contains(e.log.String(), "check") {
		t.Fatalf("error = %v, calls %s; want not_found before the check", err, e.log)
	}
}

// A root in a queue the agent cannot see goes on the lease; the answer names
// neither it nor the hidden parent.
func TestGoalSetterHidesARootTheAgentCannotSee(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	ctx, customer := context.Background(), tasks.CustomerActor("customer")
	if _, err := e.svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "ROOTQ", Name: "Roots"}); err != nil {
		t.Fatal(err)
	}
	root, err := e.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "ROOTQ", Title: "project"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := e.svc.CreateTask(ctx, customer, tasks.CreateTaskInput{ParentKey: root.Key, Title: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	leaf := e.task(t, tasks.CreateTaskInput{ParentKey: parent.Key, Queue: "WQ", Title: "order"})
	got, err := e.selectGoal(leaf.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got != (GoalSetResult{TaskID: leaf.Key, Updated: 1}) {
		t.Fatalf("result = %+v; want the root hidden", got)
	}
	answer, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, hidden := range []string{root.Key, parent.Key} {
		if strings.Contains(string(answer), hidden) {
			t.Fatalf("answer %s names hidden task %s", answer, hidden)
		}
	}
	if labels, _ := e.core.state(); labels != (modproto.IterationLabels{TaskID: leaf.Key, EpicID: root.Key}) {
		t.Fatalf("labels = %+v; want the real root", labels)
	}
}

// failingReader fails the customer's read of one key.
type failingReader struct {
	nativeTaskReader
	key string
	err error
}

func (r failingReader) GetTask(ctx context.Context, actor tasks.Actor, key string) (tasks.TaskDetail, error) {
	if key == r.key && actor.IsCustomer {
		return tasks.TaskDetail{}, r.err
	}
	return r.nativeTaskReader.GetTask(ctx, actor, key)
}

// An ancestor the walk cannot read does not fail the selection: the last
// ancestor read is the root, and a Warn names the agent, the goal, the root
// and the cause.
func TestGoalSetterWarnsOnAPartialAttribution(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	root := e.task(t, tasks.CreateTaskInput{Title: "root"})
	child := e.task(t, tasks.CreateTaskInput{ParentKey: root.Key, Title: "child"})
	e.setter.Tasks = failingReader{nativeTaskReader: e.svc, key: root.Key, err: errors.New("storage down")}
	got, err := e.selectGoal(child.Key)
	if err != nil || got.EpicID != child.Key {
		t.Fatalf("result = %+v, %v; want the goal as its own root", got, err)
	}
	assertPartialAttributionWarning(t, e.logs.String(), "worker", child.Key, child.Key, "storage down")
}

func keyJSON(key string) string { return `{"key":"` + key + `"}` }

// goalSetCall posts body to the route of h as the gateway forwards it from
// the tools socket of agent ("" iteration: none runs).
func goalSetCall(h http.Handler, agent, iteration, body string) (int, string) {
	req := httptest.NewRequest(http.MethodPost, "/tools/goal/set", strings.NewReader(body))
	if agent != "" {
		req.Header.Set(modproto.HeaderCaller, "agent")
		req.Header.Set(modproto.HeaderPrincipal, "agent:"+agent)
		req.Header.Set(modproto.HeaderAgent, agent)
	}
	if iteration != "" {
		req.Header.Set(modproto.HeaderIteration, iteration)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSuffix(rec.Body.String(), "\n")
}

// The route answers as the core's handler did: the body first (bad_json,
// missing_key), then the iteration (no_iteration), then the selection.
func TestGoalSetRouteAnswersAsTheCore(t *testing.T) {
	t.Parallel()
	e := newGoalSetEnv(t)
	task := e.task(t, tasks.CreateTaskInput{Title: "goal"})
	h := New(Config{Version: "0.200.0", GoalSet: e.setter}).Handler()
	for _, tc := range []struct {
		name, iteration, body string
		code                  int
		want                  string
	}{
		{"bad json", "worker-1", `{"key":`, http.StatusBadRequest,
			`{"error":{"code":"bad_json","message":"request body is not valid JSON"},"ok":false}`},
		{"missing key without an iteration", "", `{"key":" "}`, http.StatusBadRequest,
			`{"error":{"code":"missing_key","message":"key is required"},"ok":false}`},
		{"null body", "worker-1", `null`, http.StatusBadRequest,
			`{"error":{"code":"missing_key","message":"key is required"},"ok":false}`},
		{"no iteration", "", keyJSON(task.Key), http.StatusConflict,
			`{"error":{"code":"no_iteration","message":"no iteration is currently running"},"ok":false}`},
		{"not found", "worker-1", keyJSON("WQ-NOPE"), http.StatusNotFound,
			`{"error":{"code":"not_found","message":"task \"WQ-NOPE\" not found"},"ok":false}`},
		{"success", "worker-1", keyJSON(task.Key), http.StatusOK,
			`{"ok":true,"result":{"epic_id":"` + task.Key + `","task_id":"` + task.Key + `","updated":1}}`},
	} {
		code, body := goalSetCall(h, "worker", tc.iteration, tc.body)
		if code != tc.code || body != tc.want {
			t.Errorf("%s: %d %s; want %d %s", tc.name, code, body, tc.code, tc.want)
		}
	}
	if code, body := goalSetCall(h, "", "worker-1", keyJSON(task.Key)); code != http.StatusForbidden {
		t.Errorf("without the agent header: %d %s", code, body)
	}
	unavailable := New(Config{Version: "0.200.0"}).Handler()
	if code, body := goalSetCall(unavailable, "worker", "worker-1", keyJSON(task.Key)); code != http.StatusServiceUnavailable ||
		!strings.Contains(body, `"module_unavailable"`) {
		t.Errorf("without a GoalSetter: %d %s", code, body)
	}
}
