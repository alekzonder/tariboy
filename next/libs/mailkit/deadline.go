package mailkit

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/doug-martin/goqu/v9"
)

// Expire closes requests even if the sender has no room for a notice yet.
func (s *Store) Expire(ctx context.Context, tx *sql.Tx, now time.Time) ([]Letter, error) {
	return within(ctx, s.db, tx, func(tx *goqu.TxDatabase) ([]Letter, error) {
		id := goqu.C("id")
		expired := tx.From("mail_letters").Select(id).
			Where(goqu.C("status").Eq("pending"), goqu.C("deadline").Lte(now.UnixNano())).
			Order(goqu.C("deadline").Asc(), id.Asc()).Limit(uint(s.policy.PageSize))
		if _, err := tx.Insert("mail_outbox").Cols("letter").FromQuery(expired).
			Prepared(true).Executor().ExecContext(ctx); err != nil {
			return nil, err
		}
		if _, err := tx.Update("mail_letters").Set(goqu.Record{"status": "expired"}).
			Where(goqu.C("status").Eq("pending"), id.In(tx.From("mail_outbox").Select("letter"))).
			Prepared(true).Executor().ExecContext(ctx); err != nil {
			return nil, err
		}
		position := goqu.ROW_NUMBER().Over(goqu.W().PartitionBy("sender").OrderBy(id.Asc()))
		outbox := tx.From("mail_letters").WithDialect(returningDialect).
			Join(goqu.T("mail_outbox"), goqu.On(id.Eq(goqu.C("letter")))).
			Select(id, "sender", position.As("position"))
		queued := tx.From(goqu.T("mail_letters").As("inbox")).Select(goqu.COUNT("*")).
			Where(goqu.I("inbox.recipient").Eq(goqu.I("outbox.sender")), openLetter)
		ready := tx.From(outbox.As("outbox")).Select(id).
			Where(goqu.Or(goqu.C("sender").NotLike("agent:%"), goqu.C("position").Lte(goqu.L("? - ?", s.policy.MaxQueueSize, queued))))
		due, err := s.collect(ctx, tx, id.In(ready), false)
		if err != nil {
			return nil, err
		}
		for i, l := range due {
			notice := Letter{From: "system:mail", To: l.From, Thread: l.Thread, InReplyTo: l.ID, Subject: l.Subject, Kind: "deadline", Status: "notice", Text: fmt.Sprintf("No reply from %s to request %d by its deadline.", l.To, l.ID)}
			due[i], err = s.insert(ctx, tx, notice, "")
			if err != nil {
				return nil, err
			}
			if _, err = tx.Delete("mail_outbox").Where(goqu.C("letter").Eq(l.ID)).Prepared(true).Executor().ExecContext(ctx); err != nil {
				return nil, err
			}
		}
		return due, nil
	})
}
