package mailkit

import (
	"context"
	"database/sql"
	"math/bits"
	"time"

	"github.com/doug-martin/goqu/v9"
)

// Claim takes a FIFO prefix. A legacy letter larger than the batch travels alone.
func (s *Store) Claim(ctx context.Context, tx *sql.Tx, as, run string, now time.Time) ([]int64, error) {
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) ([]int64, error) {
		// Keep attempts as total launches, including unfinished runs from older databases.
		p := s.policy
		id := goqu.C("id")
		eligible := tx.From("mail_letters").
			LeftJoin(goqu.T("mail_delivery"), goqu.On(goqu.C("letter").Eq(id))).
			Select(id, goqu.L("length(CAST(subject AS BLOB)) + length(CAST(body AS BLOB))").As("bytes")).
			Where(goqu.C("recipient").Eq(as), openLetter,
				goqu.Or(goqu.C("deadline").IsNull(), goqu.C("deadline").Gt(now.UnixNano())),
				goqu.Or(goqu.C("letter").IsNull(), goqu.And(
					goqu.L("attempts - failures").Lt(p.MaxAttempts),
					goqu.C("failures").Lt(p.ErrorMaxAttempts), goqu.C("retry").Lte(now.UnixNano())))).
			Order(id.Asc()).Limit(uint(p.BatchSize))
		totals := tx.From(eligible.As("eligible")).WithDialect(returningDialect).
			Select(id, "bytes", goqu.SUM("bytes").Over(goqu.W().OrderBy(id.Asc())).As("total"))
		batch := tx.From(totals.As("totals")).WithDialect(returningDialect).Select(id, goqu.V(run), goqu.V(1)).
			Where(goqu.Or(goqu.C("total").Lte(p.MaxBatchSize), goqu.C("total").Eq(goqu.C("bytes")))).
			Order(id.Asc())
		var ids []int64
		err := tx.Insert("mail_delivery").WithDialect(returningDialect).
			Cols("letter", "run", "attempts").FromQuery(batch).
			OnConflict(goqu.DoUpdate("letter", goqu.Record{
				"attempts": goqu.L("attempts + 1"), "run": goqu.I("excluded.run"), "retry": nil,
			})).Returning("letter").Prepared(true).Executor().ScanValsContext(ctx, &ids)
		return ids, err
	})
}

// FinishDelivery schedules unanswered letters from completion, even across restarts.
func (s *Store) FinishDelivery(ctx context.Context, tx *sql.Tx, run string, end time.Time, failed bool) error {
	_, err := within(ctx, s.db, tx, func(tx *goqu.TxDatabase) (sql.Result, error) {
		p := s.policy
		changes := goqu.Record{"retry": end.Add(p.RetryDelay).UnixNano()}
		if failed {
			// Cap before shifting so large failure counts cannot wrap the delay.
			shifts := bits.Len64(uint64(p.ErrorRetryMaxDelay / p.ErrorRetryDelay))
			changes["failures"] = goqu.L("failures + 1")
			changes["retry"] = goqu.L("? + CASE WHEN failures >= ? THEN ? ELSE ? << failures END",
				end.UnixNano(), shifts, int64(p.ErrorRetryMaxDelay), int64(p.ErrorRetryDelay))
		}
		return tx.Update("mail_delivery").Set(changes).Where(goqu.Ex{"run": run, "retry": nil}).
			Prepared(true).Executor().ExecContext(ctx)
	})
	return err
}

func (s *Store) Current(ctx context.Context, tx *sql.Tx, as string, after int64) ([]Letter, error) {
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) ([]Letter, error) {
		assigned := tx.From("mail_delivery").Select("letter").Where(goqu.C("run").Eq(s.iterationID))
		return s.collect(ctx, tx, goqu.And(goqu.C("recipient").Eq(as), goqu.C("id").Gt(after), goqu.C("id").In(assigned)), true)
	})
}

func (s *Store) Peek(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) (Letter, error) {
		return s.single(ctx, tx, tx.From("mail_letters").Select(columns...).
			Where(goqu.Ex{"id": id, "recipient": as}).Prepared(true))
	})
}

func (s *Store) Ack(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) (Letter, error) {
		return s.single(ctx, tx, updateLetter(tx, goqu.Record{"is_read": 1}, goqu.Ex{"id": id, "recipient": as, "status": "notice"}))
	})
}
