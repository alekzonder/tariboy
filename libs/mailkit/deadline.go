package mailkit

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Expire claims a batch of due requests and delivers the notices in the same transaction.
func (s *Store) Expire(ctx context.Context, tx *sql.Tx, now time.Time) ([]Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]Letter, error) {
		rows, err := tx.QueryContext(ctx, `UPDATE mail_letters SET status='expired'
 WHERE id IN (SELECT id FROM mail_letters WHERE status='pending' AND deadline<=? ORDER BY deadline,id LIMIT 100)
 RETURNING `+columns, now.UnixNano())
		// Every claimed request must receive a notice, even across a page boundary.
		due, err := collect(rows, err, false)
		if err != nil {
			return nil, err
		}
		for i, l := range due {
			notice := Letter{From: "system:mail", To: l.From, Thread: l.Thread, InReplyTo: l.ID, Subject: l.Subject, Kind: "deadline", Status: "notice", Text: fmt.Sprintf("No reply from %s to request %d by its deadline.", l.To, l.ID)}
			due[i], err = insert(ctx, tx, notice, "")
			if err != nil {
				return nil, err
			}
		}
		return due, nil
	})
}
