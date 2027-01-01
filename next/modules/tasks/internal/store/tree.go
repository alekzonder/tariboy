package store

import (
	"fmt"

	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
	"github.com/doug-martin/goqu/v9"
	"github.com/google/uuid"
)

func terminal(category string) bool { return category == "done" || category == "cancelled" }

func (q *transaction) checkParent(task Task, parent string) error {
	if parent == "" || task.Key != "" && task.Parent == "" {
		if err := q.canRoot(task.Queue); err != nil {
			return err
		}
	}
	if task.Parent != "" {
		old, err := q.get(task.Parent)
		if err != nil {
			return err
		}
		if old.Level != "write" {
			return ErrForbidden
		}
	}
	if parent == "" {
		return nil
	}
	next, err := q.get(parent)
	if err != nil {
		return err
	}
	if next.Level != "write" {
		return ErrForbidden
	}
	if next.Queue != task.Queue {
		return taskerr.Invalid("parent in different queue", "Choose a parent in the same queue.")
	}
	if terminal(next.Category) && !terminal(task.Category) {
		return taskerr.Invalid("parent is closed", "Choose an open parent or reopen it first.")
	}
	ancestors := q.Select(goqu.V(parent)).Union(q.From("tasks").Select("tasks.parent").
		Join(goqu.T("ancestors"), goqu.On(goqu.I("ancestors.key").Eq(goqu.I("tasks.key")))))
	var cycle bool
	_, err = q.From("ancestors").WithRecursive("ancestors(key)", ancestors).Prepared(true).
		Select(goqu.V(true)).Where(goqu.Ex{"key": task.Key}).ScanValContext(q.ctx, &cycle)
	if err != nil {
		return err
	}
	if cycle {
		return taskerr.Invalid("parent cycle", "Choose a parent outside this subtree.")
	}
	return nil
}

// No closed task can contain an open child. By induction the direct
// children tell us whether the entire subtree is closed.
func (q *transaction) openChildren(key string) (bool, error) {
	var open bool
	_, err := q.From("tasks").Prepared(true).Select(goqu.V(1)).
		Join(goqu.T("statuses"), goqu.On(goqu.I("statuses.status").Eq(goqu.I("tasks.status")))).
		Where(goqu.Ex{"parent": key}, goqu.C("category").NotIn("done", "cancelled")).Limit(1).ScanValContext(q.ctx, &open)
	return open, err
}

func (q *transaction) transition(task Task, status string) error {
	var category string
	ok, err := q.From("statuses").Prepared(true).Select("category").Where(goqu.Ex{"status": status}).ScanValContext(q.ctx, &category)
	if err != nil {
		return err
	}
	if !ok {
		return taskerr.Invalid("unknown status", "See ttasks update --help for available statuses.")
	}
	if terminal(task.Category) {
		if !q.actor.Operator || status != "open" {
			return ErrForbidden
		}
		if task.Parent != "" {
			parent, err := q.get(task.Parent)
			if err != nil {
				return err
			}
			if terminal(parent.Category) {
				return taskerr.Invalid("open the parent first", "Reopen the parent before reopening this task.")
			}
		}
	}
	open, err := q.openChildren(task.Key)
	if err != nil {
		return err
	}
	if open && terminal(category) {
		return taskerr.Invalid("unfinished subtasks", "Finish or cancel all subtasks first.")
	}
	if !open && status == "waiting_subtasks" {
		return taskerr.Invalid("no unfinished subtasks", "Use waiting_subtasks only when a subtask is still open.")
	}
	return nil
}

// A cycle survives an unassigned interval and changes only on new work.
func (q *transaction) reconcile(key string) error {
	var task struct{ Status, Assignee, Instance string }
	found, err := q.From("tasks").Prepared(true).Where(goqu.Ex{"key": key}).ScanStructContext(q.ctx, &task)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	if task.Status != "waiting_subtasks" {
		if _, err := q.Delete("waiting").Prepared(true).Where(goqu.Ex{"key": key}).Executor().ExecContext(q.ctx); err != nil {
			return err
		}
		_, err := q.Delete("deliveries").Prepared(true).Where(goqu.Ex{"kind": "subtasks", "key": key}).Executor().ExecContext(q.ctx)
		return err
	}
	open, err := q.openChildren(key)
	if err != nil {
		return err
	}
	var cycle string
	ok, err := q.From("waiting").Prepared(true).Select("cycle").Where(goqu.Ex{"key": key}).ScanValContext(q.ctx, &cycle)
	if err != nil {
		return err
	}
	if !ok || open {
		cycle = "cycle_" + uuid.NewString()
		// goqu's sqlite3 dialect disables WHERE on conflict updates.
		reset := goqu.DoUpdate("key", goqu.Record{"cycle": goqu.I("excluded.cycle"), "ready": 0}).
			Where(goqu.I("waiting.ready").Eq(1))
		if _, err = q.Insert("waiting").WithDialect("default").Prepared(true).
			Rows(goqu.Record{"key": key, "cycle": cycle, "ready": 0}).
			OnConflict(reset).Executor().ExecContext(q.ctx); err != nil {
			return err
		}
		_, err = q.Delete("deliveries").Prepared(true).Where(goqu.Ex{"kind": "subtasks", "key": key}).Executor().ExecContext(q.ctx)
		return err
	}
	if _, err = q.Update("waiting").Prepared(true).Set(goqu.Record{"ready": 1}).Where(goqu.Ex{"key": key}).Executor().ExecContext(q.ctx); err != nil {
		return err
	}
	if _, err = q.Delete("deliveries").Prepared(true).Where(goqu.Ex{"kind": "subtasks", "key": key, "sent": 0}, goqu.C("instance").Neq(task.Instance)).Executor().ExecContext(q.ctx); err != nil {
		return err
	}
	if task.Instance == "" {
		return nil
	}
	return q.enqueue(Delivery{
		ID: fmt.Sprintf("subtasks:%s:%s:%s", key, cycle, task.Instance), Kind: "subtasks", Key: key, Name: task.Assignee, Instance: task.Instance,
		Subject: key + " subtasks completed", Text: "No unfinished subtasks remain. Check assignment and review " + key + " before updating its status.",
	})
}

// Keep keys stable for comments, links and live watches. The root is
// updated by edit in the same transaction as the rest of the subtree.
func (q *transaction) transfer(task Task, in Input) error {
	if !q.actor.Operator {
		return ErrForbidden
	}
	exists, err := q.From("queues").Prepared(true).Where(goqu.Ex{"prefix": in.Queue}).Select(goqu.V(true)).ScanValContext(q.ctx, new(bool))
	if err != nil {
		return err
	}
	if !exists {
		return ErrQueueNotFound
	}
	task.Queue = in.Queue
	if err := q.checkParent(task, in.Parent); err != nil {
		return err
	}
	descendants := q.From("tasks").Select("key").Where(goqu.Ex{"parent": task.Key}).UnionAll(
		q.From("tasks").Select("tasks.key").Join(goqu.T("branch"), goqu.On(goqu.I("tasks.parent").Eq(goqu.I("branch.key")))))
	var rows []Task
	if err := q.From("tasks").WithRecursive("branch(key)", descendants).Prepared(true).Select("key", "version").
		Where(goqu.C("key").In(q.From("branch").Select("key"))).ScanStructsContext(q.ctx, &rows); err != nil {
		return err
	}
	for _, row := range rows {
		q.edited[row.Key] = true
		row.Version++
		if _, err := q.Update("tasks").Prepared(true).Set(goqu.Record{"queue": in.Queue, "version": row.Version, "updated": timestamp()}).Where(goqu.Ex{"key": row.Key}).Executor().ExecContext(q.ctx); err != nil {
			return err
		}
		if err := q.event(row, "updated", 0); err != nil {
			return err
		}
	}
	return nil
}
