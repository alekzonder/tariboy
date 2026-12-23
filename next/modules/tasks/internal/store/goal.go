package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/doug-martin/goqu/v9"
)

func (s *Store) Goal(ctx context.Context, a Actor) (string, error) {
	var data string
	found, err := goqu.New("sqlite3", s.DB).From("goal_state").Select("data").Where(goqu.Ex{"instance": a.Instance}).Prepared(true).ScanValContext(ctx, &data)
	if !found && (err == nil || errors.Is(err, sql.ErrNoRows)) {
		return "{}", nil
	}
	return data, err
}

func (s *Store) SaveGoal(ctx context.Context, a Actor, data string) error {
	_, err := goqu.New("sqlite3", s.DB).Insert("goal_state").Rows(goqu.Record{"instance": a.Instance, "name": a.Name, "data": data}).
		OnConflict(goqu.DoUpdate("instance", goqu.Record{"data": data})).Prepared(true).Executor().ExecContext(ctx)
	return err
}

// Release the pin and invalidate the frozen choice in the task transaction. A rapid resume or reassignment
// before the next background scan must not resurrect it.
func (q *transaction) releaseGoal(instance, key string) error {
	if instance == "" {
		return nil
	}
	for _, field := range []string{"$.pinned", "$.Frozen"} {
		_, err := q.Update("goal_state").Prepared(true).
			Set(goqu.Record{"data": goqu.L("json_remove(data, ?)", field)}).
			Where(goqu.Ex{"instance": instance}, goqu.L("json_extract(data, ?) = ?", field, key)).
			Executor().ExecContext(q.ctx)
		if err != nil {
			return err
		}
	}
	return nil
}
