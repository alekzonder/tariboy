package mailkit

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Expire closes requests even if the sender has no room for a notice yet.
func (s *Store) Expire(ctx context.Context, tx *sql.Tx, now time.Time) ([]Letter, error) {
	return within(ctx, s.db, tx, func(tx *sql.Tx) ([]Letter, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_outbox SELECT id FROM mail_letters
 WHERE status='pending' AND deadline<=? ORDER BY deadline,id LIMIT ?`, now.UnixNano(), s.policy.PageSize); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mail_letters SET status='expired'
 WHERE status='pending' AND id IN (SELECT letter FROM mail_outbox)`); err != nil {
			return nil, err
		}
		rows, err := tx.QueryContext(ctx, "SELECT "+columns+` FROM mail_letters WHERE id IN (
 SELECT id FROM (SELECT id,sender,row_number() OVER (PARTITION BY sender ORDER BY id) AS position
 FROM mail_letters JOIN mail_outbox ON id=letter) AS sender_address
 WHERE sender NOT LIKE 'agent:%' OR position <= ? - (
 SELECT count(*) FROM mail_letters AS inbox WHERE inbox.recipient=sender_address.sender
 AND (status='pending' OR (status='notice' AND is_read=0))))
 ORDER BY id LIMIT ?`, s.policy.MaxQueueSize, s.policy.PageSize)
		due, err := s.collect(rows, err, false)
		if err != nil {
			return nil, err
		}
		for i, l := range due {
			notice := Letter{From: "system:mail", To: l.From, Thread: l.Thread, InReplyTo: l.ID, Subject: l.Subject, Kind: "deadline", Status: "notice", Text: fmt.Sprintf("No reply from %s to request %d by its deadline.", l.To, l.ID)}
			due[i], err = s.insert(ctx, tx, notice, "")
			if err != nil {
				return nil, err
			}
			if _, err = tx.ExecContext(ctx, "DELETE FROM mail_outbox WHERE letter=?", l.ID); err != nil {
				return nil, err
			}
		}
		return due, nil
	})
}
