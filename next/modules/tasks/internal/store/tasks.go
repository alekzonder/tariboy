package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/modules/tasks/internal/taskerr"
	"github.com/doug-martin/goqu/v9"
)

type transaction struct {
	*goqu.TxDatabase
	ctx    context.Context
	actor  Actor
	edited map[string]bool // Tasks already versioned by a move or reassignment.
}

func (a Actor) author() string {
	if a.Operator {
		return "customer"
	}
	if a.Name == "customer" {
		return "agent:customer"
	}
	return a.Name
}

func (s *Store) resolve(ctx context.Context, name string) (Actor, error) {
	if name == "" {
		return Actor{}, nil
	}
	if s.Resolve == nil {
		return Actor{}, ErrUnknownAgent
	}
	instance, err := s.Resolve(ctx, name)
	if err != nil {
		return Actor{}, err
	}
	if instance == "" {
		return Actor{}, ErrUnknownAgent
	}
	return Actor{Name: name, Instance: instance}, nil
}

func (s *Store) Do(ctx context.Context, actor Actor, action string, in Input) (any, error) {
	if !actor.Operator && (actor.Instance == "" || actor.Name == "") {
		return nil, ErrForbidden
	}
	if err := taskerr.CheckQueue(action, in.Queue); err != nil {
		return nil, err
	}
	if in.Offset < 0 || in.Limit < 0 || in.Limit > 100 {
		return nil, taskerr.Invalid("invalid page, limit must be at most 100", "Use --limit 0–100 and a nonnegative --offset.")
	}
	// Host calls must not hold the database connection.
	var agent Actor
	var mentions []Actor
	var resolveErr error
	switch action {
	case "create":
		agent, resolveErr = s.resolve(ctx, in.Assignee)
	case "owners", "assign", "access":
		agent, resolveErr = s.resolve(ctx, in.Agent)
	case "comment":
		mentions, resolveErr = s.mentions(ctx, actor, in.Text)
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := transaction{tx, ctx, actor, map[string]bool{}}
	body, result, err := q.request(action, in)
	if err != nil {
		return nil, err
	}
	if result != nil {
		return result, nil
	}
	if resolveErr != nil {
		return nil, resolveErr
	}
	result, err = q.run(action, in, agent, mentions)
	if err != nil {
		return nil, err
	}
	if action == "move" || action == "assign" || action == "owners" || action == "access" {
		result, err = q.afterAccessChange(action, in.Key, result)
		if err != nil {
			return nil, err
		}
	}
	if err = q.record(action, in, body, result); err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

func (q *transaction) record(action string, in Input, body string, result any) error {
	switch result.(type) {
	case []Queue, []Task, []Comment:
		return nil // fitPage already measured the encoded rows.
	}
	reserve := writeReserve
	switch action {
	case "show":
		reserve = readReserve
	case "update", "done", "move", "assign", "dismiss":
		if in.Description == nil && in.Title == "" {
			reserve = editReserve
		}
	case "access":
		if in.Operation == "remove" {
			reserve = editReserve
		}
	}
	data, err := encodeResult(result, reserve)
	if err != nil || body == "" {
		return err
	}
	_, err = q.Insert("requests").Prepared(true).Rows(goqu.Record{"actor": q.actor.Instance, "request_id": in.RequestID, "result": string(data), "body": body}).Executor().ExecContext(q.ctx)
	return err
}

func (q *transaction) request(action string, in Input) (string, any, error) {
	if in.RequestID == "" {
		return "", nil, nil
	}
	if action != "create" && action != "access" && action != "comment" {
		return "", nil, errors.New("unsupported request ID")
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		return "", nil, err
	}
	body := action + ":" + string(encoded)

	var stored struct{ Body, Result string }
	ok, err := q.From("requests").Prepared(true).Where(goqu.Ex{"actor": q.actor.Instance, "request_id": in.RequestID}).ScanStructContext(q.ctx, &stored)
	if err != nil || !ok {
		return body, nil, err
	}
	if stored.Body != body {
		return body, nil, ErrConflict
	}
	if action == "comment" {
		var comment Comment
		if err = json.Unmarshal([]byte(stored.Result), &comment); err != nil {
			return body, nil, err
		}
		_, err = q.get(comment.Key)
		return body, comment, err
	}
	task := Task{WaitingFor: []string{}, ReplyRequests: []ReplyRequest{}}
	if err = json.Unmarshal([]byte(stored.Result), &task); err != nil {
		return body, nil, err
	}
	_, err = q.get(task.Key)
	return body, task, err
}

func (q *transaction) run(action string, in Input, agent Actor, mentions []Actor) (any, error) {
	switch action {
	case "queue-create", "owners", "queues", "queue-mode":
		return q.queues(action, in, agent)
	case "create":
		return q.create(in, agent)
	case "list":
		ds := q.tasks()
		for field, value := range map[string]string{"queue": in.Queue, "parent": in.Parent, "status": in.Status, "assignee": in.Assignee} {
			if value != "" {
				ds = ds.Where(goqu.I("t." + field).Eq(value))
			}
		}
		if in.WaitingFor != "" {
			ds = ds.Where(goqu.I("t.key").In(q.From("reply_requests").Select("key").Where(goqu.Ex{"recipient": in.WaitingFor})))
		}
		return fitPage(q.list(page(ds, in)))
	}
	task, err := q.get(in.Key)
	if err != nil {
		return nil, err
	}
	switch action {
	case "show":
		return task, nil
	case "comments":
		return q.comments(in)
	case "comment":
		if task.Level == "read" {
			return nil, ErrForbidden
		}
		return q.comment(task, in, mentions)
	}
	if task.Level != "write" {
		return nil, ErrForbidden
	}
	switch action {
	case "dismiss":
		return q.dismiss(task, in)
	case "access":
		if err = q.changeMember("access", "key", task.Key, in.Operation, agent); err != nil {
			return nil, err
		}
		return task, nil
	case "done", "assign", "move", "update":
		return q.edit(task, action, in, agent)
	default:
		return nil, errors.New("unknown action")
	}
}

func page(ds *goqu.SelectDataset, in Input) *goqu.SelectDataset {
	if in.Limit == 0 {
		in.Limit = 50
	}
	return ds.Limit(uint(in.Limit)).Offset(uint(in.Offset))
}

func (q *transaction) tasks() *goqu.SelectDataset {
	level := goqu.L("'write'")
	if !q.actor.Operator {
		level = goqu.L("CASE power WHEN 3 THEN 'write' WHEN 2 THEN 'comment' ELSE 'read' END")
	}
	return q.visible().Join(goqu.T("statuses").As("s"), goqu.On(goqu.I("t.status").Eq(goqu.I("s.status")))).
		Select("t.instance", "t.id", "t.key", "t.queue", goqu.COALESCE(goqu.I("t.parent"), "").As("parent"), "t.title", "t.description", "t.assignee", "t.author", "t.status", "s.category", level.As("level"), goqu.L("'P' || t.rank").As("priority"), "t.importance", "t.version", "t.created", "t.updated").
		Order(goqu.I("t.rank").Asc(), goqu.I("t.importance").Asc(), goqu.I("t.created").Asc(), goqu.I("t.id").Asc())
}

func (q *transaction) list(ds *goqu.SelectDataset) ([]Task, error) {
	tasks := []Task{}
	if err := ds.ScanStructsContext(q.ctx, &tasks); err != nil {
		return nil, err
	}
	for i := range tasks {
		names, err := q.members("access", "key", tasks[i].Key)
		if err != nil {
			return nil, err
		}
		tasks[i].Access = names
		if err = q.loadReplies(&tasks[i]); err != nil {
			return nil, err
		}
	}
	return tasks, nil
}

func (q *transaction) get(key string) (Task, error) {
	rows, err := q.list(q.tasks().Where(goqu.Ex{"t.key": key}))
	if err != nil {
		return Task{}, err
	}
	if len(rows) == 0 {
		return Task{}, ErrNotFound
	}
	return rows[0], nil
}

func (s *Store) Candidates(ctx context.Context, a Actor) ([]Task, error) {
	if a.Instance == "" || a.Name == "" {
		return nil, ErrUnknownAgent
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := transaction{tx, ctx, a, nil}
	return q.list(q.tasks().Where(goqu.Ex{"t.assignee": a.Name, "t.instance": a.Instance, "s.category": []string{"open", "active"}}))
}

func timestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") }

func fields(in Input) (goqu.Record, error) {
	values := goqu.Record{}
	if in.Title != "" {
		if strings.TrimSpace(in.Title) == "" {
			return nil, taskerr.Invalid("empty title", "Supply a nonempty task title.")
		}
		values["title"] = in.Title
	}
	if in.Description != nil {
		values["description"] = *in.Description
	}
	if in.Importance != nil {
		values["importance"] = *in.Importance
	}
	if in.Priority != "" {
		switch in.Priority {
		case "P0", "P1", "P2", "P3":
			values["rank"] = int(in.Priority[1] - '0')
		default:
			return nil, errors.New("invalid priority")
		}
	}
	return values, nil
}

func (q *transaction) create(in Input, agent Actor) (Task, error) {
	if in.Title == "" {
		return Task{}, taskerr.Invalid("empty title", "Supply a nonempty task title.")
	}
	if in.Status != "" {
		return Task{}, errors.New("initial status is set by the queue")
	}
	if err := q.checkParent(Task{Queue: in.Queue}, in.Parent); err != nil {
		return Task{}, err
	}
	if in.Priority == "" {
		in.Priority = "P2"
	}
	if in.Importance == nil {
		in.Importance = new(int64)
	}
	if in.Description == nil {
		in.Description = new(string)
	}
	values, err := fields(in)
	if err != nil {
		return Task{}, err
	}
	match := goqu.Ex{"prefix": in.Queue}
	_, err = q.Update("queues").Prepared(true).Set(goqu.Record{"counter": goqu.L("counter+1")}).Where(match).Executor().ExecContext(q.ctx)
	if err != nil {
		return Task{}, err
	}
	var number int64
	ok, err := q.From("queues").Prepared(true).Select("counter").Where(match).ScanValContext(q.ctx, &number)
	if err != nil {
		return Task{}, err
	}
	if !ok {
		return Task{}, ErrQueueNotFound
	}
	key := fmt.Sprintf("%s-%d", in.Queue, number)
	values["key"], values["queue"] = key, in.Queue
	if in.Parent != "" {
		values["parent"] = in.Parent
	}
	values["assignee"], values["instance"] = agent.Name, agent.Instance
	values["author"] = q.actor.author()
	values["status"] = q.From("statuses").Select("status").Where(goqu.Ex{"initial": 1})
	values["created"] = timestamp()
	values["updated"] = values["created"]
	if _, err = q.Insert("tasks").Prepared(true).Rows(values).Executor().ExecContext(q.ctx); err != nil {
		return Task{}, err
	}
	return q.changed(key, "created", Task{})
}

func (q *transaction) edit(task Task, action string, in Input, agent Actor) (Task, error) {
	if in.Version != task.Version {
		return Task{}, ErrConflict
	}
	values := goqu.Record{}
	switch action {
	case "assign":
		values["assignee"], values["instance"] = agent.Name, agent.Instance
	case "move":
		if in.Queue != "" && in.Queue != task.Queue {
			if err := q.transfer(task, in); err != nil {
				return Task{}, err
			}
			values["queue"] = in.Queue
		} else {
			if err := q.checkParent(task, in.Parent); err != nil {
				return Task{}, err
			}
			if task.Parent == in.Parent {
				return task, nil
			}
		}
		values["parent"] = nil
		if in.Parent != "" {
			values["parent"] = in.Parent
		}
	case "done", "update":
		if action == "done" {
			in = Input{Status: "done"}
		}
		var err error
		values, err = fields(in)
		if err != nil {
			return Task{}, err
		}
		if in.Status != "" && in.Status != task.Status {
			if err = q.transition(task, in.Status); err != nil {
				return Task{}, err
			}
			if err = q.explicitStatus(task, in.Status, values); err != nil {
				return Task{}, err
			}
		}
		if len(values) == 0 {
			return task, nil
		}
	}
	values["version"], values["updated"] = task.Version+1, timestamp()
	_, err := q.Update("tasks").Prepared(true).Set(values).Where(goqu.Ex{"key": task.Key}).Executor().ExecContext(q.ctx)
	if err != nil {
		return Task{}, err
	}
	q.edited[task.Key] = true
	return q.changed(task.Key, "updated", task)
}

func (q *transaction) changed(key, kind string, old Task) (Task, error) {
	task, err := q.get(key)
	hidden := errors.Is(err, ErrNotFound)
	if hidden {
		// Giving away an assignment revokes access immediately, including in the response.
		internal := *q
		internal.actor = Actor{Operator: true}
		task, err = internal.get(key)
	}
	if err != nil {
		return Task{}, err
	}
	if old.Instance != task.Instance || task.Category != "open" && task.Category != "active" {
		if err = q.releaseGoal(old.Instance, key); err != nil {
			return Task{}, err
		}
	}
	for candidate := range map[string]bool{key: true, task.Parent: true, old.Parent: true} {
		if candidate != "" {
			if err = q.reconcile(candidate); err != nil {
				return Task{}, err
			}
		}
	}
	err = q.event(task, kind, 0)
	if hidden {
		return Task{Key: key, WaitingFor: []string{}, ReplyRequests: []ReplyRequest{}}, err
	}
	return task, err
}
