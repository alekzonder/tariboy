package mailkit

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func setup(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", t.TempDir()+"/test.db?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDelivery(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	p := SendParams{To: []string{"agent:b", "agent:c"}, Text: "hello", Key: "event", Notice: true}
	first, err := s.Send(ctx, nil, "module:a", p)
	if err != nil || len(first) != 2 || first[0].ID == first[1].ID {
		t.Fatal(first, err)
	}
	again, err := s.Send(ctx, nil, "module:a", p)
	if err != nil || again[0].ID != first[0].ID {
		t.Fatal(again, err)
	}
	if _, err = s.Read(ctx, nil, "agent:b", first[1].ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	b, err := s.Read(ctx, nil, "agent:b", first[0].ID)
	if err != nil || !b.Read {
		t.Fatal(b, err)
	}
	for _, a := range []string{"agent:b", "agent:c"} {
		l, err := s.List(ctx, nil, a, ListParams{})
		if err != nil || len(l) != 1 || l[0].Read != (a == "agent:b") || l[0].To != a {
			t.Fatal(l, err)
		}
	}
	other, err := s.Send(ctx, nil, "agent:d", p)
	if err != nil || other[0].ID == first[0].ID {
		t.Fatal(other, err)
	}
}

func TestRollbackAndValidation(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	p := SendParams{To: []string{"agent:b", "/bad"}, Text: "hello"}
	if _, err := s.Send(ctx, nil, "agent:a", p); err == nil {
		t.Fatal("invalid address")
	}
	p.To = p.To[:1]
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = s.Send(ctx, tx, "agent:a", p); err != nil {
		t.Fatal(err)
	}
	if l, err := s.List(ctx, tx, "agent:b", ListParams{}); err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if l, err := s.List(ctx, nil, "agent:b", ListParams{}); err != nil || len(l) != 0 {
		t.Fatal(l, err)
	}
}

func TestDeadline(t *testing.T) {
	for _, mode := range []string{"reply", "expire", "race"} {
		t.Run(mode, func(t *testing.T) {
			s := setup(t)
			ctx := t.Context()
			at := time.Now().UTC().Add(time.Hour)
			l, err := s.Send(ctx, nil, "agent:a", SendParams{To: []string{"agent:b"}, Text: "why?", Deadline: &at})
			if err != nil {
				t.Fatal(err)
			}
			id := l[0].ID
			if early, err := s.Expire(ctx, nil, at.Add(-time.Nanosecond)); err != nil || len(early) > 0 {
				t.Fatal(early, err)
			}
			p := ReplyParams{ID: id, Text: "because"}
			if _, err := s.Reply(ctx, nil, "agent:c", p); err == nil {
				t.Fatal("foreign reply")
			}
			reply := func() error { _, err := s.Reply(ctx, nil, "agent:b", p); return err }
			expire := func() {
				if _, err := s.Expire(ctx, nil, at); err != nil {
					t.Fatal(err)
				}
			}
			var result error
			switch mode {
			case "reply":
				result = reply()
				expire()
			case "expire":
				expire()
				result = reply()
			default:
				done := make(chan error, 1)
				go func() { done <- reply() }()
				expire()
				result = <-done
			}
			if more, err := s.Expire(ctx, nil, at); err != nil || len(more) != 0 {
				t.Fatal(more, err)
			}
			thread, err := s.List(ctx, nil, "agent:a", ListParams{Thread: id})
			if err != nil || len(thread) != 2 || thread[1].InReplyTo != id || thread[1].To != "agent:a" {
				t.Fatal(thread, err)
			}
			if result == nil {
				if mode == "expire" || thread[0].Status != "answered" || thread[1].Text != "because" {
					t.Fatal(thread)
				}
			} else if mode == "reply" || !errors.Is(result, ErrClosed) || thread[0].Status != "expired" || thread[1].Kind != "deadline" {
				t.Fatal(result, thread)
			}
		})
	}
}

func TestPartialRetry(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	p := SendParams{To: []string{"agent:b"}, Text: "hello", Key: "event"}
	if _, err := s.Send(ctx, nil, "module:a", p); err != nil {
		t.Fatal(err)
	}
	p.To = append(p.To, "agent:c")
	got, err := s.Send(ctx, nil, "module:a", p)
	if err != nil || len(got) != 2 || !got[0].Duplicate || got[1].Duplicate {
		t.Fatal(got, err)
	}
	l, err := s.List(ctx, nil, "agent:b", ListParams{})
	if err != nil || len(l) != 1 || l[0].Duplicate {
		t.Fatal(l, err)
	}
}

func TestPageBudget(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	at := time.Now().UTC()
	var ids []int64
	for range 20 {
		l, err := s.Send(ctx, nil, "agent:a", SendParams{To: []string{"agent:b"}, Deadline: &at, Text: strings.Repeat("x", 60<<10)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, l[0].ID)
	}
	var p ListParams
	for {
		page, err := s.List(ctx, nil, "agent:b", p)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		b, err := json.Marshal(page)
		if err != nil || len(b) > 768<<10 {
			t.Fatalf("page %d bytes: %v", len(b), err)
		}
		for _, l := range page {
			if len(ids) == 0 || ids[0] != l.ID {
				t.Fatalf("unexpected id %d", l.ID)
			}
			ids = ids[1:]
			p.After = l.ID
		}
	}
	if len(ids) != 0 {
		t.Fatal("missing", ids)
	}
	if notices, err := s.Expire(ctx, nil, at); err != nil || len(notices) != 20 {
		t.Fatal(len(notices), err)
	}
}

func TestWriteBudget(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	p := SendParams{To: []string{"agent:b", "agent:c"}, Text: strings.Repeat("<", 70<<10)}
	if _, err := s.Send(ctx, nil, "agent:a", p); !errors.Is(err, ErrTooLarge) {
		t.Fatal("expected oversize error", err)
	}
	if l, err := s.List(ctx, nil, "agent:b", ListParams{}); err != nil || len(l) != 0 {
		t.Fatal(len(l), err)
	}
	p.To = p.To[:1]
	l, err := s.Send(ctx, nil, "agent:a", p)
	if err != nil {
		t.Fatal(err)
	}
	reply := ReplyParams{ID: l[0].ID, Text: strings.Repeat("x", 768<<10)}
	if _, err := s.Reply(ctx, nil, "agent:b", reply); !errors.Is(err, ErrTooLarge) {
		t.Fatal("expected oversize error", err)
	}
	reply.Text = "ok"
	if _, err := s.Reply(ctx, nil, "agent:b", reply); err != nil {
		t.Fatal(err)
	}
}

func TestRetire(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	const address = "module:sample"
	p := SendParams{Text: "before", To: []string{"agent:a"}, Key: "event"}
	first, err := s.Send(ctx, nil, address, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, nil, "agent:a", SendParams{Text: "private", To: []string{address}}); err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := s.Retire(ctx, tx, address); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, sent := range []bool{false, true} {
		if old, err := s.List(ctx, nil, address, ListParams{Sent: sent}); err != nil || len(old) != 0 {
			t.Fatal(old, err)
		}
	}
	if _, err := s.Reply(ctx, nil, "agent:a", ReplyParams{ID: first[0].ID, Text: "secret"}); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if kept, err := s.List(ctx, nil, "agent:a", ListParams{}); err != nil || len(kept) != 1 || kept[0].Text != "before" {
		t.Fatal(kept, err)
	}
	if fresh, err := s.Send(ctx, nil, address, p); err != nil || fresh[0].Duplicate {
		t.Fatal(fresh, err)
	}
}

func TestDeliveryRetries(t *testing.T) {
	s := setup(t)
	ctx := t.Context()
	as := "agent:b"
	now := time.Now()
	send := func(notice bool) int64 {
		l, err := s.Send(ctx, nil, "agent:a", SendParams{Text: "test", To: []string{as}, Notice: notice})
		if err != nil {
			t.Fatal(err)
		}
		return l[0].ID
	}
	id := send(false)
	notice := send(true)
	claim := func(want ...int64) {
		t.Helper()
		got, err := s.Claim(ctx, nil, as, "run", now)
		if err != nil || !slices.Equal(got, want) {
			t.Fatal(got, want, err)
		}
	}
	claim(id, notice)
	if _, err := s.Ack(ctx, nil, as, id); err == nil {
		t.Fatal("request acknowledged without reply")
	}
	if _, err := s.Ack(ctx, nil, as, notice); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			claim(id)
		}
		if err := s.FinishDelivery(ctx, nil, "run", now, true); err != nil {
			t.Fatal(err)
		}
		now = now.Add((30 * time.Second << attempt) - time.Millisecond)
		claim()
		now = now.Add(time.Millisecond)
	}
	claim()
	fresh := send(false)
	claim(fresh)
	if _, err := s.Reply(ctx, nil, as, ReplyParams{ID: fresh, Text: "ok"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	claim()
}
