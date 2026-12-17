package schedule

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
)

func newStore(t *testing.T, now time.Time) *Store {
	t.Helper()
	s := storetest.Open(t)
	return NewStore(s, func() time.Time { return now })
}

func TestCancelByCorrelation(t *testing.T) {
	now := time.Date(2026, 7, 6, 10, 0, 0, 0, time.UTC)
	st := newStore(t, now)
	for _, id := range []string{"corr-1", "corr-2"} {
		if _, err := armTestDeadline(st, "alice", id, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec("INSERT INTO schedules(id,agent,kind,spec,recipient,message_template,next_fire_at,enabled,created_at) VALUES ('old','alice','oneshot','x','agent:alice','{}','2000',1,'2000')"); err != nil {
		t.Fatal(err)
	}
	// Cancelling one correlation leaves the other deadline and the plain schedule.
	if err := cancelTestDeadline(st, "corr-1"); err != nil {
		t.Fatal(err)
	}
	list, _ := st.List("alice")
	if len(list) != 1 {
		t.Fatalf("after cancel corr-1, list = %+v", list)
	}
	// Idempotent: cancelling an unknown / already-cleared correlation is a no-op.
	if err := cancelTestDeadline(st, "corr-1"); err != nil {
		t.Fatalf("re-cancel should be nil: %v", err)
	}
	// Empty correlation matches nothing (must not wipe the plain / other rows).
	if err := cancelTestDeadline(st, ""); err != nil {
		t.Fatal(err)
	}
	if list, _ = st.List("alice"); len(list) != 1 {
		t.Fatalf("empty-correlation cancel touched rows: %+v", list)
	}
	// Cancelling the remaining correlation drops only it.
	if err := cancelTestDeadline(st, "corr-2"); err != nil {
		t.Fatal(err)
	}
	if list, _ = st.List("alice"); len(list) != 0 {
		t.Fatalf("after cancel corr-2, list = %+v", list)
	}
	var n int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM schedules WHERE id='old'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func armTestDeadline(st *Store, agent, id string, at time.Time) (Schedule, error) {
	tx, err := st.db.Begin()
	if err != nil {
		return Schedule{}, err
	}
	defer tx.Rollback()
	sch := Schedule{Agent: agent, CorrelationID: id, Spec: store.FormatTime(at), Recipient: "agent:" + agent, MessageTemplate: "{}"}
	if err := st.addDeadline(tx, sch); err != nil {
		return Schedule{}, err
	}
	return sch, tx.Commit()
}

func cancelTestDeadline(st *Store, id string) error {
	tx, err := st.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := (Deadlines{Store: st}).CancelTx(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}
