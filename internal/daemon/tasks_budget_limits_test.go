package daemon

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// heldLimit is a limit of the module tasks as the core holds it.
type heldLimit struct {
	LimitUSD float64
	Values   []string
}

// tasksLimits is what the daemon's limits store holds for the module tasks,
// by scope, with the values in order.
func tasksLimits(t *testing.T, db string) map[string]heldLimit {
	t.Helper()
	out, err := readTasksLimits(db)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readTasksLimits is tasksLimits for a goroutine that may not fail the test.
func readTasksLimits(db string) (map[string]heldLimit, error) {
	st, err := store.Open(db)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	rows, err := st.DB.Query(`SELECT l.scope, l.limit_usd, v.value FROM ai_limits l
		JOIN ai_limit_values v ON v.module = l.module AND v.limit_id = l.id
		WHERE l.module = 'tasks' ORDER BY l.scope, v.value`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]heldLimit{}
	for rows.Next() {
		var scope, value string
		var usd float64
		if err := rows.Scan(&scope, &usd, &value); err != nil {
			return nil, err
		}
		l := out[scope]
		l.LimitUSD, l.Values = usd, append(l.Values, value)
		out[scope] = l
	}
	return out, rows.Err()
}

// callTask calls a task route of the daemon and returns the task it answers.
func (d *moduleDaemon) callTask(t *testing.T, method, path string, body map[string]any) tasks.Task {
	t.Helper()
	raw, err := d.cl.Call(method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	var task tasks.Task
	if err := json.Unmarshal(raw, &task); err != nil || task.Key == "" {
		t.Fatalf("%s %s = %s, %v", method, path, raw, err)
	}
	return task
}

// TestBudgetLimitFollowsTheTaskTree: the budget of a task is a limit the
// core holds, over the keys of its subtree, kept true as the tree changes.
func TestBudgetLimitFollowsTheTaskTree(t *testing.T) {
	t.Parallel()
	d := startModuleDaemon(t, newModuleBase(t), "", Options{})
	for _, q := range []string{"BL", "OPS"} {
		if _, err := d.cl.Call("POST", "/api/task-queues", map[string]any{"prefix": q, "name": q}); err != nil {
			t.Fatal(err)
		}
	}
	root := d.callTask(t, "POST", "/api/tasks", map[string]any{"queue": "BL", "title": "root"})
	scope := "task:" + root.Key
	waitLimit := func(what string, ok func(heldLimit, bool) bool) heldLimit {
		t.Helper()
		var l heldLimit
		var found bool
		if !testutil.WaitFor(10*time.Second, func() bool {
			l, found = tasksLimits(t, d.p.DB())[scope]
			return ok(l, found)
		}) {
			t.Fatalf("%s: the core holds %+v (found %v)", what, l, found)
		}
		return l
	}

	root = d.callTask(t, "PATCH", "/api/tasks/"+root.Key, map[string]any{"budget_usd": 5, "revision": root.Revision})
	waitLimit("a budget", func(l heldLimit, found bool) bool {
		return found && l.LimitUSD == 5 && reflect.DeepEqual(l.Values, []string{root.Key})
	})

	child := d.callTask(t, "POST", "/api/tasks", map[string]any{"parent_key": root.Key, "title": "child"})
	waitLimit("a subtask", func(l heldLimit, _ bool) bool { return slices.Contains(l.Values, child.Key) })

	moved := d.callTask(t, "POST", "/api/tasks/"+child.Key+"/requeue", map[string]any{"queue": "OPS"})
	// A raised budget makes the next set differ, so the wait sees it sent.
	raw, err := d.cl.Call("GET", "/api/tasks/"+root.Key, nil)
	var detail tasks.TaskDetail
	if err != nil || json.Unmarshal(raw, &detail) != nil {
		t.Fatalf("get %s = %s, %v", root.Key, raw, err)
	}
	root = d.callTask(t, "PATCH", "/api/tasks/"+root.Key, map[string]any{"budget_usd": 7, "revision": detail.Task.Revision})
	l := waitLimit("a raised budget", func(l heldLimit, _ bool) bool { return l.LimitUSD == 7 })
	if !slices.Contains(l.Values, child.Key) || slices.Contains(l.Values, moved.Key) {
		t.Fatalf("values after the requeue = %v; want the old key %s and not the new %s", l.Values, child.Key, moved.Key)
	}

	d.callTask(t, "PATCH", "/api/tasks/"+root.Key, map[string]any{"budget_usd": 0, "revision": root.Revision})
	waitLimit("a removed budget", func(_ heldLimit, found bool) bool { return !found })
	if all := tasksLimits(t, d.p.DB()); len(all) != 0 {
		t.Fatalf("limits after the budget was removed = %+v; want none", all)
	}
}

// TestBudgetLimitsAreRegisteredBeforeReady: a budget stored before the
// daemon starts is a limit of the core when the daemon reports ready.
func TestBudgetLimitsAreRegisteredBeforeReady(t *testing.T) {
	t.Parallel()
	base := testutil.ShortDir(t)
	db := paths.New(base).DB()
	storetest.Seed(t, db)
	st, err := store.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO task_queues(prefix, name, created_at, updated_at)
			VALUES ('BL', 'Budgets', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, budget_usd, created_at, updated_at)
			VALUES (1, 'BL-root', 'BL', 'root', 'open', 'user:customer', 'user:customer', 3,
			'2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO tasks(id, task_key, queue_prefix, parent_id, title, status, author, customer, created_at, updated_at)
			VALUES (2, 'BL-kid', 'BL', 1, 'child', 'open', 'user:customer', 'user:customer',
			'2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
	} {
		if _, err := st.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	type atReady struct {
		limits map[string]heldLimit
		err    error
	}
	ready := make(chan atReady, 1)
	opts := daemonTestOptions(Options{BaseDir: base, Listen: "unix", LogLevel: "error",
		Ready: func() {
			limits, err := readTasksLimits(db)
			ready <- atReady{limits, err}
		}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, opts) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("daemon did not shut down")
		}
	})
	var held atReady
	select {
	case held = <-ready:
	case err := <-done:
		t.Fatalf("Run returned before Ready: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("daemon never became ready")
	}
	want := map[string]heldLimit{"task:BL-root": {LimitUSD: 3, Values: []string{"BL-kid", "BL-root"}}}
	if held.err != nil || !reflect.DeepEqual(held.limits, want) {
		t.Fatalf("limits at ready = %+v, %v; want %+v", held.limits, held.err, want)
	}
}
