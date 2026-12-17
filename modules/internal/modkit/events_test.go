package modkit

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// cursorStore is an in-memory cursor.
type cursorStore struct {
	mu    sync.Mutex
	value int64
	saved []int64
}

func (c *cursorStore) load() (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value, nil
}

func (c *cursorStore) save(seq int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.value = seq
	c.saved = append(c.saved, seq)
	return nil
}

func (c *cursorStore) get() int64 { v, _ := c.load(); return v }

func runFollow(t *testing.T, core modkit.Core, cur *cursorStore, handle func(modproto.Event) error, onExpired func() error) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- modkit.FollowEvents(ctx, core, nil, cur.load, handle, cur.save, onExpired)
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("FollowEvents = %v, want nil after the context ended", err)
				}
			case <-time.After(5 * time.Second):
				t.Error("FollowEvents did not return after the context ended")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func TestFollowEventsExpiredCursorAgainstRealCore(t *testing.T) {
	f := newCoreFixture(t)
	for range 5 {
		f.addEvent(t, modproto.EventAgentCreated, "a")
	}
	if _, err := f.store.DB.Exec(`DELETE FROM module_events WHERE seq <= 3`); err != nil {
		t.Fatal(err)
	}
	cur := &cursorStore{value: 1} // older than the oldest kept event (4)
	var mu sync.Mutex
	var seen []int64
	expired := 0
	stop := runFollow(t, f.client, cur, func(e modproto.Event) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, e.Seq)
		return nil
	}, func() error {
		mu.Lock()
		defer mu.Unlock()
		expired++
		return nil
	})
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 5 }) {
		t.Fatalf("cursor = %d, want 5; seen %v", cur.get(), seen)
	}
	// A live event after recovery is delivered too.
	f.addEvent(t, modproto.EventAgentRemoved, "a")
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 6 }) {
		t.Fatalf("cursor = %d, want 6", cur.get())
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	if expired != 1 {
		t.Fatalf("onExpired ran %d times, want 1", expired)
	}
	if len(seen) != 3 || seen[0] != 4 || seen[1] != 5 || seen[2] != 6 {
		t.Fatalf("seen = %v, want [4 5 6]", seen)
	}
	cur.mu.Lock()
	defer cur.mu.Unlock()
	if cur.saved[0] != 3 {
		t.Fatalf("saved = %v, want the cursor 3 (first_seq-1) saved before reading on", cur.saved)
	}
}

func TestFollowEventsExpiredAfterEmptiedLog(t *testing.T) {
	f := newCoreFixture(t)
	for range 3 {
		f.addEvent(t, modproto.EventAgentCreated, "a")
	}
	if _, err := f.store.DB.Exec(`DELETE FROM module_events`); err != nil {
		t.Fatal(err)
	}
	cur := &cursorStore{value: 0}
	expired := make(chan struct{}, 10)
	stop := runFollow(t, f.client, cur, func(modproto.Event) error { return nil },
		func() error { expired <- struct{}{}; return nil })
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 3 }) {
		t.Fatalf("cursor = %d, want 3 (the end of an emptied log)", cur.get())
	}
	f.addEvent(t, modproto.EventAgentCreated, "b")
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 4 }) {
		t.Fatalf("cursor = %d, want 4", cur.get())
	}
	stop()
	if len(expired) != 1 {
		t.Fatalf("onExpired ran %d times, want 1", len(expired))
	}
}

// A cursor ahead of the log (tariboyd.db restored from an older copy) is
// expired: onExpired runs once, the kept events are delivered from the start
// and a new event follows, instead of waiting until seq catches up.
func TestFollowEventsCursorAheadOfTheLog(t *testing.T) {
	f := newCoreFixture(t)
	for range 2 {
		f.addEvent(t, modproto.EventAgentCreated, "a")
	}
	cur := &cursorStore{value: 40}
	var mu sync.Mutex
	var seen []int64
	expired := 0
	stop := runFollow(t, f.client, cur, func(e modproto.Event) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, e.Seq)
		return nil
	}, func() error {
		mu.Lock()
		defer mu.Unlock()
		expired++
		return nil
	})
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 2 }) {
		t.Fatalf("cursor = %d, want 2; seen %v", cur.get(), seen)
	}
	f.addEvent(t, modproto.EventAgentRemoved, "a")
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 3 }) {
		t.Fatalf("cursor = %d, want 3", cur.get())
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	if expired != 1 || len(seen) != 3 || seen[0] != 1 || seen[2] != 3 {
		t.Fatalf("onExpired ran %d times, seen %v; want once and [1 2 3]", expired, seen)
	}
}

// A cursor ahead of a log that never had an event (a restored copy from
// before any event, or a fresh daemon) recovers to 0 once and does not loop
// on cursor_expired.
func TestFollowEventsCursorAheadOfAnEmptyLog(t *testing.T) {
	f := newCoreFixture(t)
	cur := &cursorStore{value: 5}
	expired := make(chan struct{}, 10)
	stop := runFollow(t, f.client, cur, func(modproto.Event) error { return nil },
		func() error { expired <- struct{}{}; return nil })
	if !testutil.WaitFor(5*time.Second, func() bool { return len(expired) > 0 }) {
		t.Fatal("onExpired never ran for a cursor ahead of an empty log")
	}
	f.addEvent(t, modproto.EventAgentCreated, "b")
	if !testutil.WaitFor(5*time.Second, func() bool { return cur.get() == 1 }) {
		t.Fatalf("cursor = %d, want 1", cur.get())
	}
	stop()
	if len(expired) != 1 {
		t.Fatalf("onExpired ran %d times, want 1", len(expired))
	}
}
