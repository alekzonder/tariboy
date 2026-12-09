package tasks

import (
	"context"
	"math"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// budgetLimits is svc.BudgetLimits, failing the test on an error.
func budgetLimits(t *testing.T, svc *Service) []modproto.AILimit {
	t.Helper()
	limits, err := svc.BudgetLimits(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return limits
}

// limitOf is the limit of the task key among limits.
func limitOf(limits []modproto.AILimit, key string) (modproto.AILimit, bool) {
	i := slices.IndexFunc(limits, func(l modproto.AILimit) bool { return l.Scope == "task:"+key })
	if i < 0 {
		return modproto.AILimit{}, false
	}
	return limits[i], true
}

// withOldKeys is keys and every old key of the tasks of keys.
func withOldKeys(t *testing.T, svc *Service, keys ...string) []string {
	t.Helper()
	out := slices.Clone(keys)
	for _, key := range keys {
		rows, err := svc.db.Query(`SELECT a.old_key FROM task_key_aliases a JOIN tasks t ON t.id = a.task_id
			WHERE t.task_key = ?`, key)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var old string
			if err := rows.Scan(&old); err != nil {
				t.Fatal(err)
			}
			out = append(out, old)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// allSpendKeys is every key and every old key of the store.
func allSpendKeys(t *testing.T, svc *Service) []string {
	t.Helper()
	rows, err := svc.db.Query(`SELECT task_key FROM tasks UNION SELECT old_key FROM task_key_aliases ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return keys
}

// checkLimitsMatchSubtreeSpend records one AI request of a distinct power of
// two on every key and old key of the store, then checks that each limit's
// values add up to exactly what the old SQL check (oracleSubtreeSpend) sums
// for its task: a value the old check counts and the limit lacks, or one it
// has and the old check does not count, changes the sum. The spending the
// service reads through the ledger (subtreeBudget) has the same values and
// the same sum.
func checkLimitsMatchSubtreeSpend(t *testing.T, svc *Service, limits []modproto.AILimit) {
	t.Helper()
	if _, err := svc.db.Exec(`DELETE FROM ai_requests`); err != nil {
		t.Fatal(err)
	}
	cost := map[string]float64{}
	for i, key := range allSpendKeys(t, svc) {
		cost[key] = math.Ldexp(1, i)
		spend(t, svc, key, cost[key])
	}
	for _, l := range limits {
		var id int64
		if err := svc.db.QueryRow(`SELECT id FROM tasks WHERE 'task:' || id = ?`, l.ID).Scan(&id); err != nil {
			t.Fatalf("limit %s names no task: %v", l.ID, err)
		}
		want, err := oracleSubtreeSpend(context.Background(), svc.db, id)
		if err != nil {
			t.Fatal(err)
		}
		var got float64
		for _, v := range l.Values {
			got += cost[v]
		}
		if got != want {
			t.Errorf("limit %s: its values %v add up to %v; the old subtree sum is %v", l.ID, l.Values, got, want)
		}
		level, err := svc.subtreeBudget(context.Background(), id, "")
		if err != nil {
			t.Fatal(err)
		}
		if level.SpentUSD != want || !slices.Equal(level.Values, l.Values) {
			t.Errorf("limit %s: the spending read through the ledger is %v over %v; want %v over the limit's values",
				l.ID, level.SpentUSD, level.Values, want)
		}
	}
}

// TestBudgetLimitsFollowTheTree: every task with a budget has one limit over
// the keys and old keys of its subtree, as stored; a closed task keeps its
// limit, a task with budget 0 has none, a requeued task's key stays with its
// tree, and a move takes the moved keys from one limit to the other.
func TestBudgetLimitsFollowTheTree(t *testing.T) {
	t.Parallel()
	svc, root, child := budgetTree(t)
	ctx := context.Background()
	actor := operatorOf(svc)
	if _, err := svc.CreateQueue(ctx, actor, CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	grandchild, err := svc.CreateTask(ctx, actor, CreateTaskInput{ParentKey: child.Key, Title: "grandchild"})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := svc.CreateTask(ctx, actor, CreateTaskInput{ParentKey: grandchild.Key, Title: "leaf"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "TASK", Title: "other root"})
	if err != nil {
		t.Fatal(err)
	}
	unbudgeted, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "TASK", Title: "no budget"})
	if err != nil {
		t.Fatal(err)
	}
	// The leaf has an old key: a legacy numeric key the migration rewrote.
	if _, err := svc.db.Exec(`UPDATE tasks SET task_key = 'TASK-17' WHERE id = ?`, leaf.ID); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacyKeys(svc.db, func() time.Time { return time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC) }); err != nil {
		t.Fatal(err)
	}
	// The migration also rewrites a random key that happens to be all
	// digits, so every task is read again by its id.
	for _, task := range []*Task{&root, &child, &grandchild, &leaf, &other, &unbudgeted} {
		var err error
		if *task, err = taskByID(ctx, svc.db, task.ID); err != nil {
			t.Fatal(err)
		}
	}
	setBudget(t, svc, root.Key, 10)
	setBudget(t, svc, grandchild.Key, 2.5)
	setBudget(t, svc, other.Key, 4)
	setBudget(t, svc, unbudgeted.Key, 3)
	setBudget(t, svc, unbudgeted.Key, 0)

	// A requeued task leaves a cancelled task under its key in the tree.
	sibling, err := svc.CreateTask(ctx, actor, CreateTaskInput{ParentKey: root.Key, Title: "requeued"})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := svc.RequeueTask(ctx, actor, sibling.Key, RequeueInput{Queue: "OPS"})
	if err != nil {
		t.Fatal(err)
	}
	// A closed task keeps its limit: its subtree can still spend.
	done := "done"
	other = storedTask(t, svc, other.Key)
	if _, err := svc.UpdateTask(ctx, actor, other.Key, UpdateTaskInput{Status: &done, Revision: other.Revision}); err != nil {
		t.Fatal(err)
	}

	limits := budgetLimits(t, svc)
	// Every old key of the tasks is expected, TASK-17 among them.
	want := map[string][]string{
		root.Key:       withOldKeys(t, svc, root.Key, child.Key, grandchild.Key, leaf.Key, sibling.Key),
		grandchild.Key: withOldKeys(t, svc, grandchild.Key, leaf.Key),
		other.Key:      withOldKeys(t, svc, other.Key),
	}
	if !slices.Contains(want[grandchild.Key], "TASK-17") {
		t.Fatalf("the leaf's old key is missing from %v", want[grandchild.Key])
	}
	if len(limits) != len(want) {
		t.Fatalf("limits = %+v; want one for each of %v", limits, want)
	}
	for key, values := range want {
		l, ok := limitOf(limits, key)
		if !ok {
			t.Fatalf("no limit of %s in %+v", key, limits)
		}
		task := storedTask(t, svc, key)
		slices.Sort(values)
		got := slices.Clone(l.Values)
		slices.Sort(got)
		if !reflect.DeepEqual(got, values) {
			t.Errorf("values of %s = %v; want %v", key, got, values)
		}
		head := modproto.AILimit{ID: "task:" + strconv.FormatInt(task.ID, 10), Label: "task_id", Values: l.Values,
			LimitUSD: task.BudgetUSD, Message: "budget exceeded: task " + key, Scope: "task:" + key}
		if !reflect.DeepEqual(l, head) {
			t.Errorf("limit of %s = %+v; want %+v", key, l, head)
		}
	}
	if l, ok := limitOf(limits, moved.Key); ok {
		t.Errorf("the requeued task %s, a root without a budget, has a limit: %+v", moved.Key, l)
	}
	checkLimitsMatchSubtreeSpend(t, svc, limits)

	// The grandchild moves from under the root to under the other root.
	grandchild = storedTask(t, svc, grandchild.Key)
	if _, err := svc.MoveTask(ctx, actor, grandchild.Key, MoveInput{ParentKey: other.Key, Revision: grandchild.Revision}); err != nil {
		t.Fatal(err)
	}
	limits = budgetLimits(t, svc)
	if l, _ := limitOf(limits, root.Key); slices.Contains(l.Values, grandchild.Key) || slices.Contains(l.Values, "TASK-17") {
		t.Errorf("the root keeps the moved subtree: %v", l.Values)
	}
	if l, _ := limitOf(limits, other.Key); !slices.Contains(l.Values, leaf.Key) || !slices.Contains(l.Values, "TASK-17") {
		t.Errorf("the other root lacks the moved subtree: %v", l.Values)
	}
	checkLimitsMatchSubtreeSpend(t, svc, limits)
}

// TestBudgetLimitsOfAStoreWithoutBudgets is empty, not nil: a sync of it
// removes every limit of the module.
func TestBudgetLimitsOfAStoreWithoutBudgets(t *testing.T) {
	t.Parallel()
	svc, _, _ := budgetTree(t)
	if limits := budgetLimits(t, svc); limits == nil || len(limits) != 0 {
		t.Fatalf("limits = %#v; want an empty set", limits)
	}
}

// TestCommandsThatChangeTheLimitsMarkThem: each committed command that can
// change the set of limits marks it changed; one that cannot leaves it.
func TestCommandsThatChangeTheLimitsMarkThem(t *testing.T) {
	t.Parallel()
	svc, root, child := budgetTree(t)
	ctx := context.Background()
	actor := operatorOf(svc)
	if _, err := svc.CreateQueue(ctx, actor, CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	marked := func(name string, run func()) {
		t.Helper()
		svc.limitsChanged.Store(false)
		run()
		if !svc.limitsChanged.Load() {
			t.Errorf("%s left the limits unmarked", name)
		}
	}
	marked("a budget change", func() { setBudget(t, svc, root.Key, 5) })
	var sub Task
	marked("a subtask", func() {
		var err error
		if sub, err = svc.CreateTask(ctx, actor, CreateTaskInput{ParentKey: child.Key, Title: "sub"}); err != nil {
			t.Fatal(err)
		}
	})
	marked("a move", func() {
		sub = storedTask(t, svc, sub.Key)
		if _, err := svc.MoveTask(ctx, actor, sub.Key, MoveInput{ParentKey: root.Key, Revision: sub.Revision}); err != nil {
			t.Fatal(err)
		}
	})
	marked("a requeue", func() {
		if _, err := svc.RequeueTask(ctx, actor, sub.Key, RequeueInput{Queue: "OPS"}); err != nil {
			t.Fatal(err)
		}
	})
	bundle, err := svc.ExportTask(ctx, actor, child.Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateQueue(ctx, actor, CreateQueueInput{Prefix: "IMP", Name: "Imported"}); err != nil {
		t.Fatal(err)
	}
	bundle.Queue = "IMP"
	for i := range bundle.Tasks {
		bundle.Tasks[i].Key = "IMP-" + bundle.Tasks[i].Key[len("TASK-"):]
		if bundle.Tasks[i].ParentKey != "" {
			bundle.Tasks[i].ParentKey = "IMP-" + bundle.Tasks[i].ParentKey[len("TASK-"):]
		}
	}
	bundle.RootKey = bundle.Tasks[0].Key
	marked("an import", func() {
		if _, err := svc.ImportTask(ctx, actor, bundle); err != nil {
			t.Fatal(err)
		}
	})

	svc.limitsChanged.Store(false)
	title := "renamed"
	current := storedTask(t, svc, child.Key)
	if _, err := svc.UpdateTask(ctx, actor, child.Key, UpdateTaskInput{Title: &title, Revision: current.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "TASK", Title: "a root"}); err != nil {
		t.Fatal(err)
	}
	if svc.limitsChanged.Load() {
		t.Error("a title change and a new root without a budget marked the limits")
	}
}

// TestBudgetLimitsStartMarked: a new service has never sent its limits, so
// its first sync sends them.
func TestBudgetLimitsStartMarked(t *testing.T) {
	t.Parallel()
	if svc := newTestService(t); !svc.limitsChanged.Load() {
		t.Fatal("a new service does not mark its limits changed")
	}
}
