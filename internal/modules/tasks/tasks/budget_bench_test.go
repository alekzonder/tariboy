package tasks_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// The benchmarks compare the task budget check and the tasks.budget read as
// Tasks ran them in SQL on ai_requests (the test oracle in
// budget_oracle_test.go) with what runs now: the core's limits the module
// registers, and the spending read through the module API. They live here
// because the oracle is reachable only from the tests of this package.

// budgetBenchTree is a task tree under one limit: a root with a budget no
// spending reaches, and a task three levels under it whose requests are
// checked, with keys more keys in the root's subtree and perKey AI requests
// for each key.
type budgetBenchTree struct {
	st      *store.Store
	svc     *tasks.Service
	rootID  int64
	rootKey string
	leafKey string
}

func newBudgetBenchTree(b *testing.B, keys, perKey int) budgetBenchTree {
	b.Helper()
	st := storetest.Open(b)
	db := taskstest.Open(b).DB
	ctx := context.Background()
	svc := tasks.NewService(db, "customer", time.Now)
	// The service reads spending (setting a budget does) through the real
	// module API.
	core := moduleapitest.NewCore(b, st, mail.New(st, time.Now, intentDirectory{}), moduleapitest.TasksIdentity())
	svc.SetMailroom(core)
	svc.SetLedger(core)
	customer := tasks.CustomerActor("customer")
	if err := svc.EnsureDefaultQueue(ctx); err != nil {
		b.Fatal(err)
	}
	create := func(parent string) tasks.Task {
		b.Helper()
		task, err := svc.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "TASK", ParentKey: parent, Title: "bench"})
		if err != nil {
			b.Fatal(err)
		}
		return task
	}
	root := create("")
	child := create(root.Key)
	mid := create(child.Key)
	leaf := create(mid.Key)
	budget := 1e9
	detail, err := svc.GetTask(ctx, customer, root.Key)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := svc.UpdateTask(ctx, customer, root.Key, tasks.UpdateTaskInput{BudgetUSD: &budget, Revision: detail.Task.Revision}); err != nil {
		b.Fatal(err)
	}

	tx, err := db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	subtree := []string{root.Key, child.Key, mid.Key, leaf.Key}
	for i := len(subtree); i < keys; i++ {
		key := fmt.Sprintf("TASK-b%d", i)
		if _, err := tx.Exec(`INSERT INTO tasks(task_key, queue_prefix, parent_id, position, title, author, customer, created_at, updated_at)
			VALUES (?, 'TASK', ?, ?, 'bench', 'customer', 'customer', '2026-12-09T12:00:00Z', '2026-12-09T12:00:00Z')`,
			key, child.ID, i); err != nil {
			b.Fatal(err)
		}
		subtree = append(subtree, key)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}

	usage, err := st.DB.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer usage.Rollback()
	ins, err := usage.Prepare(`INSERT INTO ai_requests(id, ts, agent, cost_usd, task_id) VALUES (?, '2026-12-09T12:00:00.000000000Z', 'dev', 0.0123, ?)`)
	if err != nil {
		b.Fatal(err)
	}
	defer ins.Close()
	for i, key := range subtree {
		for j := range perKey {
			if _, err := ins.Exec(fmt.Sprintf("r%d-%d", i, j), key); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := usage.Commit(); err != nil {
		b.Fatal(err)
	}
	return budgetBenchTree{st: st, svc: svc, rootID: root.ID, rootKey: root.Key, leafKey: leaf.Key}
}

var budgetBenchSizes = []struct {
	name         string
	keys, perKey int
}{
	{"keys=200", 200, 20},
	{"keys=20000", 20000, 2},
}

// BenchmarkTaskBudgetCheck measures one check of a request labelled with the
// key of a task three levels under a limit that is not exhausted, the common
// case: the whole subtree's spending is summed and the request is served.
// before runs the independent recursive oracle, including the cost of
// transferring the keys between stores. now runs the core's ailimits.Check
// over the limits the module registers from the same tree.
func BenchmarkTaskBudgetCheck(b *testing.B) {
	ctx := context.Background()
	for _, size := range budgetBenchSizes {
		tree := newBudgetBenchTree(b, size.keys, size.perKey)
		b.Run(size.name+"/before", func(b *testing.B) {
			for b.Loop() {
				if _, over, err := tasks.OldExhaustedBudget(ctx, tree.svc, tree.st.Reader(), tree.leafKey); err != nil || over {
					b.Fatalf("old check of %s: over %v, %v", tree.leafKey, over, err)
				}
			}
		})
		b.Run(size.name+"/now", func(b *testing.B) {
			limits, err := tree.svc.BudgetLimits(ctx)
			if err != nil {
				b.Fatal(err)
			}
			if len(limits) != 1 || len(limits[0].Values) != size.keys {
				b.Fatalf("limits %d; want one of %d values", len(limits), size.keys)
			}
			store := ailimits.New(tree.st)
			if _, err := store.Replace("tasks", limits); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if _, over, err := store.Check("task_id", tree.leafKey); err != nil || over {
					b.Fatalf("check of %s: over %v, %v", tree.leafKey, over, err)
				}
			}
		})
	}
}

// BenchmarkTaskBudgetCommand measures tasks.budget of the root of the
// 200-key tree: before is the direct sum of its subtree's spending in SQL on
// ai_requests (the oracle); now is the service's TaskBudget, which reads the
// task and sums the spending through the real module API (one POST
// ai/usage/sum on a unix socket, served by moduleapitest).
func BenchmarkTaskBudgetCommand(b *testing.B) {
	ctx := context.Background()
	tree := newBudgetBenchTree(b, budgetBenchSizes[0].keys, budgetBenchSizes[0].perKey)
	b.Run("before", func(b *testing.B) {
		for b.Loop() {
			if spent, err := tasks.OldSubtreeSpend(ctx, tree.svc, tree.st.Reader(), tree.rootID); err != nil || spent == 0 {
				b.Fatalf("old sum: %v, %v", spent, err)
			}
		}
	})
	b.Run("now", func(b *testing.B) {
		customer := tasks.CustomerActor("customer")
		for b.Loop() {
			if budget, err := tree.svc.TaskBudget(ctx, customer, tree.rootKey); err != nil || budget.SpentUSD == 0 {
				b.Fatalf("budget of %s: %+v, %v", tree.rootKey, budget, err)
			}
		}
	})
}
