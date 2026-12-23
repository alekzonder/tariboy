package store

import (
	"errors"
	"fmt"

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
		return errors.New("parent in different queue")
	}
	if terminal(next.Category) && !terminal(task.Category) {
		return errors.New("parent is closed")
	}
	var cycle bool
	_, err = q.Select(goqu.L(`EXISTS(WITH RECURSIVE ancestors(key) AS (
   SELECT ? UNION SELECT t.parent FROM tasks t JOIN ancestors a ON a.key=t.key
 ) SELECT 1 FROM ancestors WHERE key=?)`, parent, task.Key)).Prepared(true).ScanValContext(q.ctx, &cycle)
	if err != nil {
		return err
	}
	if cycle {
		return errors.New("parent cycle")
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
		return errors.New("unknown status")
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
				return errors.New("open the parent first")
			}
		}
	}
	open, err := q.openChildren(task.Key)
	if err != nil {
		return err
	}
	if open && terminal(category) {
		return errors.New("unfinished subtasks")
	}
	if !open && status == "waiting_subtasks" {
		return errors.New("no unfinished subtasks")
	}
	return nil
}

// A cycle survives an unassigned interval and changes only on new work.
func (q *transaction) reconcile(key string) error {
	var status, name, instance string
	if err := q.QueryRowContext(q.ctx, "SELECT status,assignee,instance FROM tasks WHERE key=?", key).Scan(&status, &name, &instance); err != nil {
		return err
	}
	if status != "waiting_subtasks" {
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
		cycle = uuid.NewString()
		if _, err = q.ExecContext(q.ctx, `INSERT INTO waiting(key,cycle,ready) VALUES(?,?,0)
 ON CONFLICT(key) DO UPDATE SET cycle=excluded.cycle,ready=0 WHERE waiting.ready=1`, key, cycle); err != nil {
			return err
		}
		_, err = q.Delete("deliveries").Prepared(true).Where(goqu.Ex{"kind": "subtasks", "key": key}).Executor().ExecContext(q.ctx)
		return err
	}
	if _, err = q.Update("waiting").Prepared(true).Set(goqu.Record{"ready": 1}).Where(goqu.Ex{"key": key}).Executor().ExecContext(q.ctx); err != nil {
		return err
	}
	if _, err = q.Delete("deliveries").Prepared(true).Where(goqu.Ex{"kind": "subtasks", "key": key, "sent": 0}, goqu.C("instance").Neq(instance)).Executor().ExecContext(q.ctx); err != nil {
		return err
	}
	if instance == "" {
		return nil
	}
	return q.enqueue(Delivery{
		ID: fmt.Sprintf("subtasks:%s:%s:%s", key, cycle, instance), Kind: "subtasks", Key: key, Name: name, Instance: instance,
		Subject: key + " subtasks completed", Text: "No unfinished subtasks remain. Check assignment and review " + key + " before updating its status.",
	})
}
