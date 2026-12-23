package events

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
)

func setup(t *testing.T, base string, retain int) (*storage.Store, *Bus) {
	t.Helper()
	store, err := storage.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	bus, err := Open(store.DB, retain)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	return store, bus
}

func replay(t *testing.T, b *Bus, consumer string, n int) []Event {
	t.Helper()
	batch, err := b.Replay(t.Context(), consumer)
	if err != nil || len(batch) != n {
		t.Fatalf("want %d events, got %v, %v", n, batch, err)
	}
	return batch
}

func appendEvents(t *testing.T, s *storage.Store, b *Bus, n int) Event {
	t.Helper()
	var event Event
	err := s.Update(t.Context(), func(tx *sql.Tx) error {
		for i := range n {
			var err error
			event, err = b.Append(t.Context(), tx, "created", i)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func TestReplayRestartAndReset(t *testing.T) {
	base := t.TempDir()
	s, b := setup(t, base, 2)
	ctx := t.Context()
	replay(t, b, "a", 0)
	first := appendEvents(t, s, b, 1)
	replay(t, b, "b", 0)
	if e := replay(t, b, "a", 1)[0]; e.ID != first.ID || e.Name != "created" || string(e.Data) != "0" {
		t.Fatal(e)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, b = setup(t, base, 2)
	if replay(t, b, "a", 1)[0].ID != first.ID {
		t.Fatal("missing redelivery")
	}
	if err := b.Ack(ctx, "a", first.ID); err != nil {
		t.Fatal(err)
	}
	replay(t, b, "a", 0)
	last := appendEvents(t, s, b, 2)
	replay(t, b, "a", 2)
	if err := b.Ack(ctx, "a", last.ID); err != nil {
		t.Fatal(err)
	}
	boundary := appendEvents(t, s, b, 1)
	reset := replay(t, b, "b", 1)[0]
	if !reset.Reset || reset.ID != boundary.ID {
		t.Fatal(reset)
	}
	if err := b.Ack(ctx, "b", reset.ID-1); err == nil {
		t.Fatal("partial reset acknowledgment accepted")
	}
	if again := replay(t, b, "b", 1)[0]; !again.Reset || again.ID != reset.ID {
		t.Fatal("reset lost after failed acknowledgment", again)
	}
	next := appendEvents(t, s, b, 1)
	if err := b.Ack(ctx, "b", reset.ID); err != nil {
		t.Fatal(err)
	}
	if replay(t, b, "b", 1)[0].ID != next.ID {
		t.Fatal("lost event after reset")
	}
	replay(t, b, "a", 2)
}

func TestReplayBatch(t *testing.T) {
	s, b := setup(t, t.TempDir(), 101)
	replay(t, b, "a", 0)
	last := appendEvents(t, s, b, 101)
	batch := replay(t, b, "a", 100)
	if err := b.Ack(t.Context(), "a", last.ID); err == nil {
		t.Fatal("acked an unread event")
	}
	if err := b.Ack(t.Context(), "a", batch[99].ID); err != nil {
		t.Fatal(err)
	}
	replay(t, b, "a", 1)
}

func TestRollbackAndDelivery(t *testing.T) {
	s, b := setup(t, t.TempDir(), 2)
	replay(t, b, "a", 0)
	ch, cancel := b.Subscribe()
	defer cancel()
	abort := errors.New("abort")
	err := s.Update(t.Context(), func(tx *sql.Tx) error {
		if _, err := b.Append(t.Context(), tx, "rolled_back", nil); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	replay(t, b, "a", 0)
	event := appendEvents(t, s, b, 1)
	b.Notify(event)
	if err := b.Publish("progress", 3); err != nil {
		t.Fatal(err)
	}
	if e := <-ch; e.ID != event.ID {
		t.Fatal(e)
	}
	if e := <-ch; e.ID != 0 || e.Name != "progress" {
		t.Fatal(e)
	}
	replay(t, b, "a", 1)
}

func TestSlowSubscriberDisconnected(t *testing.T) {
	_, b := setup(t, t.TempDir(), 2)
	slow, cancel := b.Subscribe()
	defer cancel()
	fast, stop := b.Subscribe()
	defer stop()
	for i := 0; i <= cap(slow); i++ {
		if err := b.Publish("progress", 1); err != nil {
			t.Fatal(err)
		}
		if _, ok := <-fast; !ok {
			t.Fatal("lost fast subscriber")
		}
	}
	for range slow {
	}
	b.Close()
	if _, ok := <-fast; ok {
		t.Fatal("subscriber left open")
	}
}

func TestIndependentPayloads(t *testing.T) {
	_, b := setup(t, t.TempDir(), 2)
	done := make(chan struct{}, 8)
	for range cap(done) {
		ch, _ := b.Subscribe()
		go func() {
			for e := range ch {
				e.Data[0] = 'x'
			}
			done <- struct{}{}
		}()
	}
	for range 64 {
		b.Notify(Event{Data: []byte("1")})
	}
	b.Close()
	for range cap(done) {
		<-done
	}
}

func TestForgetIsScoped(t *testing.T) {
	s, b := setup(t, t.TempDir(), 10)
	replay(t, b, "a", 0)
	replay(t, b, "b", 0)
	appendEvents(t, s, b, 1)
	if err := s.Update(t.Context(), func(tx *sql.Tx) error { return b.Forget(t.Context(), tx, "a") }); err != nil {
		t.Fatal(err)
	}
	replay(t, b, "a", 0)
	replay(t, b, "b", 1)
}
