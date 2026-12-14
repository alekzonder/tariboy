package tasks_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// budgetVerdict is what a check of one key decides: the key of the task
// whose limit refuses it, that task's limit and what its subtree spent.
type budgetVerdict struct {
	Key      string
	LimitUSD float64
	SpentUSD float64
	Over     bool
}

// TestBudgetLimitsDecideAsTheTaskBudgetCheck: for every key and old key of a
// tree with budgets at two levels, an alias, a requeued task and spending at,
// just below and above the limits, the core's limits the module registered
// refuse exactly where the task budget check refused, with the same limit
// and spending. It is the net under the switch of the proxy from the task
// budget check to the core's limits. The task budget check is the old one in
// SQL on ai_requests (tasks.OldExhaustedBudget, kept as a test oracle); the
// service, which now reads the spending through the module API, must decide
// as it did too.
func TestBudgetLimitsDecideAsTheTaskBudgetCheck(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	db := taskstest.Open(t).DB
	ctx := context.Background()
	svc := tasks.NewService(db, "customer", time.Now)
	// The service reads the spending through the real module API.
	core := moduleapitest.NewCore(t, st, mail.New(st, time.Now, intentDirectory{}), moduleapitest.TasksIdentity())
	svc.SetMailroom(core)
	svc.SetLedger(core)
	customer := tasks.CustomerActor("customer")
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "OPS", Name: "Ops"}); err != nil {
		t.Fatal(err)
	}
	create := func(in tasks.CreateTaskInput) int64 {
		t.Helper()
		task, err := svc.CreateTask(ctx, customer, in)
		if err != nil {
			t.Fatal(err)
		}
		return task.ID
	}
	keyOf := func(id int64) string {
		t.Helper()
		var key string
		if err := db.QueryRow(`SELECT task_key FROM tasks WHERE id = ?`, id).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	setBudget := func(id int64, usd float64) {
		t.Helper()
		key := keyOf(id)
		detail, err := svc.GetTask(ctx, customer, key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.UpdateTask(ctx, customer, key, tasks.UpdateTaskInput{BudgetUSD: &usd, Revision: detail.Task.Revision}); err != nil {
			t.Fatal(err)
		}
	}
	spend := func(key string, cost float64) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO ai_requests(id, ts, agent, cost_usd, task_id)
			VALUES (lower(hex(randomblob(8))), '2026-12-09T12:00:00.000000000Z', 'dev', ?, ?)`, cost, key); err != nil {
			t.Fatal(err)
		}
	}

	// Tree A: budgets at two levels; the leaf has an old key.
	rootA := create(tasks.CreateTaskInput{Queue: "TASK", Title: "root A"})
	childA := create(tasks.CreateTaskInput{ParentKey: keyOf(rootA), Title: "child A"})
	midA := create(tasks.CreateTaskInput{ParentKey: keyOf(childA), Title: "mid A"})
	leafA := create(tasks.CreateTaskInput{ParentKey: keyOf(midA), Title: "leaf A"})
	// Tree B: spent just below its limit. Tree C: spent above it, with a
	// requeued task under it.
	rootB := create(tasks.CreateTaskInput{Queue: "TASK", Title: "root B"})
	childB := create(tasks.CreateTaskInput{ParentKey: keyOf(rootB), Title: "child B"})
	rootC := create(tasks.CreateTaskInput{Queue: "TASK", Title: "root C"})
	childC := create(tasks.CreateTaskInput{ParentKey: keyOf(rootC), Title: "child C"})
	// Seed one alias directly.
	if _, err := db.Exec(`INSERT INTO task_key_aliases(old_key, task_id, created_at)
		VALUES ('TASK-17', ?, '2026-12-09T12:00:00.000000000Z')`, leafA); err != nil {
		t.Fatal(err)
	}
	requeued, err := svc.RequeueTask(ctx, customer, keyOf(childC), tasks.RequeueInput{Queue: "OPS"})
	if err != nil {
		t.Fatal(err)
	}
	setBudget(rootA, 10)
	setBudget(midA, 2.5)
	setBudget(rootB, 4)
	setBudget(rootC, 1)

	// Tree A: the mid task's subtree spent exactly its limit (the old and
	// the new key of the leaf), the root's spent just below its own.
	spend("TASK-17", 1.5)
	spend(keyOf(leafA), 1)
	spend(keyOf(childA), 7.4999994) // rounds to 7.499999: the root spent 9.999999
	// Tree B: just below its limit; 0.0000004 is lost to the rounding.
	spend(keyOf(childB), 3.9999994)
	// Tree C: above; the requeued task's new key is not in the tree.
	spend(keyOf(childC), 1.25)
	spend(requeued.Key, 50)

	limits, err := svc.BudgetLimits(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := ailimits.New(st)
	if _, err := store.Replace("tasks", limits); err != nil {
		t.Fatal(err)
	}

	rows, err := db.Query(`SELECT task_key FROM tasks UNION SELECT old_key FROM task_key_aliases ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	keys = append(keys, "TASK-unknown")

	over := 0
	for _, key := range keys {
		block, blocked, err := tasks.OldExhaustedBudget(ctx, svc, st.Reader(), key)
		if err != nil {
			t.Fatal(err)
		}
		// The service, reading its spending through the module API, decides
		// as the old check did.
		now, nowBlocked, err := tasks.CheckBudget(ctx, svc, key)
		if err != nil {
			t.Fatal(err)
		}
		if now != block || nowBlocked != blocked {
			t.Errorf("%s: the service decides %+v %v; the old check decided %+v %v", key, now, nowBlocked, block, blocked)
		}
		hit, found, err := store.Check("task_id", key)
		if err != nil {
			t.Fatal(err)
		}
		want := budgetVerdict{Over: blocked}
		if blocked {
			want.Key, want.LimitUSD, want.SpentUSD = block.Key, block.BudgetUSD, block.SpentUSD
			over++
		}
		got := budgetVerdict{Over: found}
		if found {
			got.Key, got.LimitUSD, got.SpentUSD = strings.TrimPrefix(hit.Scope, "task:"), hit.LimitUSD, hit.SpentUSD
			if hit.Message != "budget exceeded: task "+got.Key || hit.Module != "tasks" {
				t.Errorf("%s: hit %+v does not name its task", key, hit)
			}
		}
		if got != want {
			t.Errorf("%s: the core's limits decide %+v; the task budget check decided %+v", key, got, want)
		}
	}
	// The mid task's subtree (mid, leaf, the leaf's old key) and tree C
	// (root, the requeued task left under its old key) are refused.
	if over != 5 {
		t.Errorf("%d keys refused; want 5 of %v", over, keys)
	}
}
