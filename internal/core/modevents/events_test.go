package modevents

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var at = time.Date(2026, time.December, 8, 10, 0, 0, 0, time.UTC)

func appendOne(t *testing.T, s *store.Store, typ, agent string) {
	t.Helper()
	tx, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := AppendTx(tx, typ, agent, map[string]any{"name": agent}, at); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestAppendAndReadFilters(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	l := New(s)
	appendOne(t, s, "agent.created", "a")
	appendOne(t, s, "agent.removed", "a")
	appendOne(t, s, "agent.created", "b")

	all, err := l.Read(context.Background(), 0, nil, 10, 0)
	if err != nil || len(all) != 3 {
		t.Fatalf("all = %v, %v", all, err)
	}
	if all[0].Seq >= all[1].Seq || all[0].Agent != "a" || all[0].Data["name"] != "a" || all[0].TS != store.FormatTime(at) {
		t.Fatalf("event = %+v", all[0])
	}
	created, _ := l.Read(context.Background(), 0, []string{"agent.created"}, 10, 0)
	if len(created) != 2 {
		t.Fatalf("created = %v", created)
	}
	page, _ := l.Read(context.Background(), all[0].Seq, nil, 1, 0)
	if len(page) != 1 || page[0].Seq != all[1].Seq {
		t.Fatalf("page = %v", page)
	}
}

func TestAppendNilDataStoresEmptyObject(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	tx, _ := s.DB.Begin()
	if err := AppendTx(tx, "x", "", nil, at); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var data string
	if err := s.DB.QueryRow(`SELECT data FROM module_events`).Scan(&data); err != nil || data != "{}" {
		t.Fatalf("data = %q, %v", data, err)
	}
}

func TestEventRollsBackWithTransaction(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	tx, _ := s.DB.Begin()
	if err := AppendTx(tx, "x", "a", nil, at); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM module_events`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows = %d, %v", n, err)
	}
}

func TestLongPollReturnsOnNotify(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	l := New(s)
	done := make(chan []int64, 1)
	go func() {
		ev, _ := l.Read(context.Background(), 0, nil, 10, 10*time.Second)
		var seqs []int64
		for _, e := range ev {
			seqs = append(seqs, e.Seq)
		}
		done <- seqs
	}()
	// Keep appending and notifying until the reader has returned: the reader
	// may not have started waiting yet.
	deadline := time.After(10 * time.Second)
	appendOne(t, s, "agent.created", "a")
	for {
		l.Notify()
		select {
		case seqs := <-done:
			if len(seqs) != 1 {
				t.Fatalf("seqs = %v", seqs)
			}
			return
		case <-deadline:
			t.Fatal("long poll did not return")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestLongPollEmptyAtDeadline(t *testing.T) {
	t.Parallel()
	l := New(storetest.Open(t))
	start := time.Now()
	ev, err := l.Read(context.Background(), 0, nil, 10, 50*time.Millisecond)
	if err != nil || len(ev) != 0 || ev == nil {
		t.Fatalf("ev = %#v, %v", ev, err)
	}
	if time.Since(start) < 40*time.Millisecond {
		t.Fatal("returned before the deadline")
	}
}

func TestLongPollEndsWithContext(t *testing.T) {
	t.Parallel()
	l := New(storetest.Open(t))
	// The deadline is long enough for the first query under -race, which
	// otherwise fails with the context error before the wait begins.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	ev, err := l.Read(ctx, 0, nil, 10, time.Minute)
	if err != nil || len(ev) != 0 {
		t.Fatalf("ev = %v, %v", ev, err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("read waited %v past the context", d)
	}
}

// At daemon shutdown a reader waiting the full 25 s returns at once with an
// empty list, so http.Server.Shutdown does not wait for the long poll.
func TestLongPollEndsAtShutdown(t *testing.T) {
	t.Parallel()
	l := New(storetest.Open(t))
	type result struct {
		n   int
		err error
		at  time.Time
	}
	got := make(chan result, 1)
	go func() {
		ev, err := l.Read(context.Background(), 0, nil, 10, 25*time.Second)
		got <- result{len(ev), err, time.Now()}
	}()
	time.Sleep(50 * time.Millisecond) // let the reader start waiting
	signalled := time.Now()
	l.Shutdown()
	select {
	case r := <-got:
		if r.err != nil || r.n != 0 {
			t.Fatalf("read = %d events, %v", r.n, r.err)
		}
		if d := r.at.Sub(signalled); d > time.Second {
			t.Fatalf("returned %v after shutdown", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("long poll still waiting after shutdown")
	}
	// A read that starts after shutdown does not wait either; Shutdown twice is safe.
	l.Shutdown()
	start := time.Now()
	if _, err := l.Read(context.Background(), 0, nil, 10, 25*time.Second); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("read after shutdown waited %v", d)
	}
}

func TestCursorExpiredRule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := storetest.Open(t)
	l := New(s)
	// A fresh log: cursor 0 is valid.
	if _, err := l.Read(ctx, 0, nil, 10, 0); err != nil {
		t.Fatalf("fresh: %v", err)
	}
	for range 5 {
		appendOne(t, s, "agent.created", "a")
	}
	if _, err := s.DB.Exec(`DELETE FROM module_events WHERE seq <= 3`); err != nil {
		t.Fatal(err)
	}
	// first = 4: cursor 3 is the last pruned event and is fine, 2 is expired.
	if ev, err := l.Read(ctx, 3, nil, 10, 0); err != nil || len(ev) != 2 {
		t.Fatalf("cursor 3: %v, %v", ev, err)
	}
	if _, err := l.Read(ctx, 2, nil, 10, 0); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("cursor 2: %v", err)
	}
	// An emptied table: next seq is 6, so cursor 5 is valid and 4 is expired.
	if _, err := s.DB.Exec(`DELETE FROM module_events`); err != nil {
		t.Fatal(err)
	}
	if ev, err := l.Read(ctx, 5, nil, 10, 0); err != nil || len(ev) != 0 {
		t.Fatalf("emptied, cursor 5: %v, %v", ev, err)
	}
	if _, err := l.Read(ctx, 4, nil, 10, 0); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("emptied, cursor 4: %v", err)
	}
	if _, err := l.Read(ctx, 0, nil, 10, 0); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("emptied, cursor 0: %v", err)
	}
}

// A cursor ahead of the last issued seq (the daemon database was restored
// from an older copy) is expired, with the first seq the log can return, so
// the reader reconciles instead of waiting until seq catches up.
func TestCursorAheadOfTheLogExpires(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := storetest.Open(t)
	l := New(s)
	// A fresh log: cursor 0 is valid, any later cursor is ahead of it.
	var expired *ExpiredError
	if _, err := l.Read(ctx, 7, nil, 10, 0); !errors.As(err, &expired) || expired.First != 1 {
		t.Fatalf("fresh, cursor 7: %v, want expired with first 1", err)
	}
	if ev, err := l.Read(ctx, expired.First-1, nil, 10, 0); err != nil || len(ev) != 0 {
		t.Fatalf("fresh, cursor first-1: %v, %v", ev, err)
	}
	for range 3 {
		appendOne(t, s, "agent.created", "a")
	}
	if ev, err := l.Read(ctx, 3, nil, 10, 0); err != nil || len(ev) != 0 {
		t.Fatalf("cursor 3 = last: %v, %v", ev, err)
	}
	if _, err := l.Read(ctx, 4, nil, 10, 0); !errors.As(err, &expired) || expired.First != 1 {
		t.Fatalf("cursor 4: %v, want expired with first 1", err)
	}
	// An empty log after seq 3: first is 4, and cursor 3 (first - 1) reads.
	if _, err := s.DB.Exec(`DELETE FROM module_events`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(ctx, 9, nil, 10, 0); !errors.As(err, &expired) || expired.First != 4 {
		t.Fatalf("emptied, cursor 9: %v, want expired with first 4", err)
	}
	if ev, err := l.Read(ctx, expired.First-1, nil, 10, 0); err != nil || len(ev) != 0 {
		t.Fatalf("emptied, cursor first-1: %v, %v", ev, err)
	}
}

func TestPublishConcurrentRestart(t *testing.T) {
	path := t.TempDir() + "/events.db"
	storetest.Seed(t, path)
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	l := New(s)
	req := modproto.PublishEventRequest{ID: "abc", Type: "module.one.ready", Data: map[string]any{"n": 1}}
	authorized := func() error { return nil }
	wake := l.waiter()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if seq, err := l.Publish(t.Context(), "one", 1, req, authorized); err != nil || seq != 1 {
				t.Errorf("%d: %v", seq, err)
			}
		})
	}
	wg.Wait()
	select {
	case <-wake:
	default:
		t.Fatal("no notification")
	}
	if _, err := s.DB.Exec("DELETE FROM module_events"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	l = New(s)
	if seq, err := l.Publish(t.Context(), "one", 1, req, authorized); err != nil || seq != 1 {
		t.Fatalf("%d: %v", seq, err)
	}
	if _, err := l.Read(t.Context(), 0, nil, 1, 0); !errors.Is(err, ErrCursorExpired) {
		t.Fatal(err)
	}
	if rows, err := l.Read(t.Context(), 1, nil, 1, 0); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	if _, err := l.Publish(t.Context(), "one", 2, req, authorized); !errors.Is(err, ErrEventConflict) {
		t.Fatal(err)
	}
}

func TestPublishRollback(t *testing.T) {
	s := storetest.Open(t)
	l := New(s)
	wake := l.waiter()
	req := modproto.PublishEventRequest{ID: "first", Type: "module.one.ready", Data: map[string]any{}}
	if _, err := s.DB.Exec("CREATE TRIGGER reject_receipt BEFORE INSERT ON module_event_receipts BEGIN SELECT RAISE(ABORT,'test'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Publish(t.Context(), "one", 1, req, func() error { return nil }); err == nil {
		t.Fatal("receipt insert should fail")
	}
	if rows, err := l.Read(t.Context(), 0, nil, 1, 0); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	select {
	case <-wake:
		t.Fatal("notified before commit")
	default:
	}
}
