package mailkit

import (
	"context"
	"database/sql"
	"time"
)

const maxAttempts = 5

// Claim counts launches, including those where the agent never calls tmail.
func (s *Store) Claim(ctx context.Context, tx *sql.Tx, as, run string, now time.Time) ([]int64, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]int64, error) {
		rows, err := tx.QueryContext(ctx, `INSERT INTO mail_delivery(letter,run,attempts)
 SELECT id,?,1 FROM mail_letters LEFT JOIN mail_delivery ON letter=id
 WHERE recipient=? AND (status='pending' OR (status='notice' AND is_read=0))
 AND (deadline IS NULL OR deadline>?) AND (letter IS NULL OR (attempts<? AND retry<=?))
 ORDER BY id LIMIT 10
 ON CONFLICT(letter) DO UPDATE SET attempts=attempts+1,run=excluded.run,retry=NULL
 RETURNING letter`, run, as, now.UnixNano(), maxAttempts, now.UnixNano())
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
		return tx.ExecContext(ctx, `UPDATE mail_delivery SET
 retry=? + CASE WHEN ? THEN min(?, ? << failures) ELSE ? END,
 failures=CASE WHEN ? THEN failures+1 ELSE 0 END WHERE run=?`,
			end.UnixNano(), failed, 10*time.Minute, 30*time.Second, time.Second, failed, run)
	})
	return err
}

func (s *Store) Current(ctx context.Context, tx *sql.Tx, as string, after int64) ([]Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]Letter, error) {
		rows, err := tx.QueryContext(ctx, "SELECT "+columns+` FROM mail_letters
 WHERE recipient=? AND id>? AND id IN (SELECT letter FROM mail_delivery WHERE run=?) ORDER BY id`, as, after, s.iterationID)
		return collect(rows, err, true)
	})
}

func (s *Store) Peek(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) (Letter, error) {
		return scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM mail_letters WHERE id=? AND recipient=?", id, as))
	})
}

func (s *Store) Ack(ctx context.Context, tx *sql.Tx, as string, id int64) (Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) (Letter, error) {
		return scan(tx.QueryRowContext(ctx, "UPDATE mail_letters SET is_read=1 WHERE id=? AND recipient=? AND status='notice' RETURNING "+columns, id, as))
	})
}
