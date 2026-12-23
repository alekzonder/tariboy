package store

import (
	"context"
	"errors"
	"regexp"

	"github.com/doug-martin/goqu/v9"
)

// Only direct grants propagate. Reading an ancestor cannot open its other children.
const rights = `(WITH RECURSIVE
 direct(key, power) AS (
   SELECT key, 3 FROM tasks WHERE instance=?
   UNION SELECT key, 2 FROM access WHERE instance=?
 ),
 down(key, power) AS (
   SELECT key, power FROM direct
   UNION SELECT t.key, d.power FROM tasks t JOIN down d ON t.parent=d.key
 ),
 up(key) AS (
   SELECT key FROM direct
   UNION SELECT t.parent FROM tasks t JOIN up u ON t.key=u.key WHERE t.parent IS NOT NULL
 )
 SELECT key, MAX(power) AS power FROM (
   SELECT key, power FROM down
   UNION ALL SELECT key, 1 FROM up
   UNION ALL SELECT key, 3 FROM tasks WHERE queue IN (SELECT queue FROM owners WHERE instance=?)
 ) GROUP BY key) AS rights`

func (q *transaction) visible() *goqu.SelectDataset {
	ds := q.From(goqu.T("tasks").As("t")).Prepared(true)
	if q.actor.Operator {
		return ds
	}
	id := q.actor.Instance
	return ds.Join(goqu.L(rights, id, id, id), goqu.On(goqu.I("rights.key").Eq(goqu.I("t.key"))))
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

var prefix = regexp.MustCompile("^[A-Z][A-Z0-9]{0,31}$")

func (q *transaction) queues(action string, in Input, agent Actor) (any, error) {
	ds := q.From("queues").Prepared(true).Select("prefix", "model").Order(goqu.C("prefix").Asc())
	if action != "queues" {
		if !q.actor.Operator {
			return nil, ErrForbidden
		}
		if !prefix.MatchString(in.Queue) {
			return nil, errors.New("invalid queue prefix")
		}
		if action == "queue-create" {
			if _, err := q.Insert("queues").Prepared(true).Rows(goqu.Record{"prefix": in.Queue}).Executor().ExecContext(q.ctx); err != nil {
				return nil, err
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
		return nil, ErrNotFound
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
	err := goqu.New("sqlite3", s.DB).ScanStructsContext(ctx, &agents, `
 SELECT name,instance FROM owners
 UNION SELECT name,instance FROM access
 UNION SELECT assignee,instance FROM tasks WHERE instance<>''
 UNION SELECT name,instance FROM deliveries WHERE sent=0 AND instance<>''
 UNION SELECT name,instance FROM goal_state`)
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
	q := transaction{tx, ctx, Actor{Operator: true}}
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
	return tx.Commit()
}
