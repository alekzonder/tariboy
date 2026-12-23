package mailkit

import (
	"context"
	"database/sql"
	"math/bits"
	"time"
)

// Claim takes a FIFO prefix. A legacy letter larger than the batch travels alone.
func (s *Store) Claim(ctx context.Context, tx *sql.Tx, as, run string, now time.Time) ([]int64, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]int64, error) {
		// Keep attempts as total launches, including unfinished runs from older databases.
		p := s.policy
		rows, err := tx.QueryContext(ctx, `WITH eligible AS (
 SELECT id,length(CAST(subject AS BLOB))+length(CAST(body AS BLOB)) AS bytes
 FROM mail_letters LEFT JOIN mail_delivery ON letter=id
 WHERE recipient=? AND (status='pending' OR (status='notice' AND is_read=0))
 AND (deadline IS NULL OR deadline>?) AND (letter IS NULL OR (attempts-failures<? AND failures<? AND retry<=?))
 ORDER BY id LIMIT ?)
 INSERT INTO mail_delivery(letter,run,attempts)
 SELECT id,?,1 FROM (SELECT id,bytes,sum(bytes) OVER (ORDER BY id) AS total FROM eligible)
 WHERE total<=? OR total=bytes ORDER BY id
 ON CONFLICT(letter) DO UPDATE SET attempts=attempts+1,run=excluded.run,retry=NULL
 RETURNING letter`, as, now.UnixNano(), p.MaxAttempts, p.ErrorMaxAttempts, now.UnixNano(), p.BatchSize, run, p.MaxBatchSize)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	})
}

// FinishDelivery schedules unanswered letters from completion, even across restarts.
func (s *Store) FinishDelivery(ctx context.Context, tx *sql.Tx, run string, end time.Time, failed bool) error {
	_, err := within(ctx, s.db, tx, func(tx *sql.Tx) (sql.Result, error) {
		p := s.policy
		if !failed {
			return tx.ExecContext(ctx, "UPDATE mail_delivery SET retry=? WHERE run=? AND retry IS NULL", end.Add(p.RetryDelay).UnixNano(), run)
		}
		// Cap before shifting so large failure counts cannot wrap the delay.
		shifts := bits.Len64(uint64(p.ErrorRetryMaxDelay / p.ErrorRetryDelay))
		return tx.ExecContext(ctx, `UPDATE mail_delivery SET failures=failures+1,
 retry=? + CASE WHEN failures>=? THEN ? ELSE ? << failures END
 WHERE run=? AND retry IS NULL`, end.UnixNano(), shifts, p.ErrorRetryMaxDelay, p.ErrorRetryDelay, run)
	})
	return err
}

func (s *Store) Current(ctx context.Context, tx *sql.Tx, as string, after int64) ([]Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]Letter, error) {
		rows, err := tx.QueryContext(ctx, "SELECT "+columns+` FROM mail_letters
 WHERE recipient=? AND id>? AND id IN (SELECT letter FROM mail_delivery WHERE run=?) ORDER BY id LIMIT ?`, as, after, s.iterationID, s.policy.PageSize)
		return s.collect(rows, err, true)
	})
}

func (s *Store) Peek(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) (Letter, error) {
		return s.single(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM mail_letters WHERE id=? AND recipient=?", id, as))
	})
}

func (s *Store) Ack(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) (Letter, error) {
		return s.single(tx.QueryRowContext(ctx, "UPDATE mail_letters SET is_read=1 WHERE id=? AND recipient=? AND status='notice' RETURNING "+columns, id, as))
	})
}
