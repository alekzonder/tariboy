package store

import (
	"context"
	"errors"

	"github.com/doug-martin/goqu/v9"
)

// Only direct grants propagate. Reading an ancestor cannot open its other children.
func (q *transaction) rights() *goqu.SelectDataset {
	match := goqu.Ex{"instance": q.actor.Instance}
	direct := q.From("tasks").Select("key", goqu.V(3)).Where(match).
		Union(q.From("access").Select("key", goqu.V(2)).Where(match))
	down := q.From("direct").Select("key", "power").Union(
		q.From("tasks").Select("tasks.key", "down.power").
			Join(goqu.T("down"), goqu.On(goqu.I("tasks.parent").Eq(goqu.I("down.key")))))
	up := q.From("direct").Select("key").Union(
		q.From("tasks").Select("tasks.parent").
			Join(goqu.T("up"), goqu.On(goqu.I("tasks.key").Eq(goqu.I("up.key")))).
			Where(goqu.I("tasks.parent").IsNotNull()))
	owned := q.From("owners").Select("queue").Where(match)
	all := q.From("down").Select("key", "power").
		UnionAll(q.From("up").Select("key", goqu.V(1))).
		UnionAll(q.From("tasks").Select("key", goqu.V(3)).Where(goqu.C("queue").In(owned)))
	return q.From(all.As("grants")).WithRecursive("direct(key,power)", direct).
		WithRecursive("down(key,power)", down).WithRecursive("up(key)", up).
		Select("key", goqu.MAX("power").As("power")).GroupBy("key")
}

func (q *transaction) visible() *goqu.SelectDataset {
	ds := q.From(goqu.T("tasks").As("t")).Prepared(true)
	if q.actor.Operator {
		return ds
	}
	return ds.Join(q.rights().As("rights"), goqu.On(goqu.I("rights.key").Eq(goqu.I("t.key"))))
}

func (q *transaction) canRoot(queue string) error {
	if q.actor.Operator {
		return nil
	}
	var ok bool
	_, err := q.From("owners").Prepared(true).Select(goqu.V(true)).Where(goqu.Ex{"queue": queue, "instance": q.actor.Instance}).ScanValContext(q.ctx, &ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (q *transaction) members(table, field, key string) ([]string, error) {
	names := []string{}
	err := q.From(table).Prepared(true).Select("name").Where(goqu.Ex{field: key}).Order(goqu.C("name").Asc()).ScanValsContext(q.ctx, &names)
	return names, err
}

func (q *transaction) changeMember(table, field, key, op string, agent Actor) error {
	if agent.Instance == "" {
		return ErrUnknownAgent
	}
	match := goqu.Ex{field: key, "instance": agent.Instance}
	switch op {
	case "add":
		_, err := q.Insert(table).Prepared(true).Rows(goqu.Record{field: key, "instance": agent.Instance, "name": agent.Name}).OnConflict(goqu.DoNothing()).Executor().ExecContext(q.ctx)
		return err
	case "remove":
		_, err := q.Delete(table).Prepared(true).Where(match).Executor().ExecContext(q.ctx)
		return err
	default:
		return errors.New("operation must be add or remove")
	}
}

func (q *transaction) queues(action string, in Input, agent Actor) (any, error) {
	ds := q.From("queues").Prepared(true).Select("prefix", "model", "reply_mode").Order(goqu.C("prefix").Asc())
	if action != "queues" {
		if !q.actor.Operator {
			return nil, ErrForbidden
		}
		if action == "queue-mode" {
			if err := q.setReplyMode(in); err != nil {
				return nil, err
			}
		}
		if action == "queue-create" {
			result, err := q.Insert("queues").Prepared(true).Rows(goqu.Record{"prefix": in.Queue}).OnConflict(goqu.DoNothing()).Executor().ExecContext(q.ctx)
			if err != nil {
				return nil, err
			}
			if n, err := result.RowsAffected(); err != nil {
				return nil, err
			} else if n == 0 {
				return nil, ErrConflict
			}
		}
		ds = ds.Where(goqu.Ex{"prefix": in.Queue})
	} else {
		if !q.actor.Operator {
			owned := q.From("owners").Prepared(true).Select("queue").Where(goqu.Ex{"instance": q.actor.Instance})
			ds = ds.Where(goqu.Or(goqu.C("prefix").In(owned), goqu.C("prefix").In(q.visible().Select("t.queue"))))
		}
		ds = page(ds, in)
	}
	queues := []Queue{}
	if err := ds.ScanStructsContext(q.ctx, &queues); err != nil {
		return nil, err
	}
	if action != "queues" && len(queues) == 0 {
		return nil, ErrQueueNotFound
	}
	if action == "owners" {
		if err := q.changeMember("owners", "queue", in.Queue, in.Operation, agent); err != nil {
			return nil, err
		}
	}
	for i := range queues {
		owners, err := q.members("owners", "queue", queues[i].Prefix)
		if err != nil {
			return nil, err
		}
		queues[i].Owners = owners
	}
	if action == "queues" {
		return fitPage(queues, nil)
	}
	return queues[0], nil
}

func (s *Store) Agents(ctx context.Context) ([]Actor, error) {
	agents := []Actor{}
	q := goqu.New("sqlite3", s.DB)
	assigned := goqu.C("instance").Neq("")
	err := q.From("owners").Prepared(true).Select("name", "instance").
		Union(q.From("access").Select("name", "instance")).
		Union(q.From("tasks").Select("assignee", "instance").Where(assigned)).
		Union(q.From("deliveries").Select("name", "instance").Where(goqu.Ex{"sent": 0}, assigned)).
		Union(q.From("goal_state").Select("name", "instance")).ScanStructsContext(ctx, &agents)
	return agents, err
}

// Remove revokes one lifetime only. Historical authors are retained.
func (s *Store) Remove(ctx context.Context, a Actor) error {
	if a.Instance == "" {
		return ErrUnknownAgent
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := transaction{tx, ctx, Actor{Operator: true}, map[string]bool{}}
	var removed []string
	if err := tx.From("access").Prepared(true).Select("key").Where(goqu.Ex{"instance": a.Instance}).ScanValsContext(ctx, &removed); err != nil {
		return err
	}
	for _, table := range []string{"owners", "access", "goal_state", "deliveries"} {
		if _, err := tx.Delete(table).Prepared(true).Where(goqu.Ex{"instance": a.Instance}).Executor().ExecContext(ctx); err != nil {
			return err
		}
	}
	assigned, err := q.list(q.tasks().Where(goqu.Ex{"t.instance": a.Instance}))
	if err != nil {
		return err
	}
	for _, task := range assigned {
		if _, err = q.edit(task, "assign", Input{Version: task.Version}, Actor{}); err != nil {
			return err
		}
	}
	if err = q.reconcileReplies(removed...); err != nil {
		return err
	}
	return tx.Commit()
}

func (q *transaction) afterAccessChange(action, key string, result any) (any, error) {
	var accessChanged []string
	if action == "access" {
		accessChanged = []string{key}
	}
	if err := q.reconcileReplies(accessChanged...); err != nil {
		return nil, err
	}
	if err := q.cancelRevoked(); err != nil {
		return nil, err
	}
	if task, ok := result.(Task); ok && task.Level != "" {
		return q.get(task.Key)
	}
	return result, nil
}
