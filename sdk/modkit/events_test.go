package modkit

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// The follower timings are package variables, so these tests change them for
// the whole package and are therefore not parallel.
func fastFollow(t *testing.T) {
	t.Helper()
	oldWait, oldMin, oldMax, oldPoll := followWait, followMinBackoff, followMaxBackoff, followMinPoll
	followWait, followMinBackoff, followMaxBackoff, followMinPoll = 0, time.Millisecond, 5*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() {
		followWait, followMinBackoff, followMaxBackoff, followMinPoll = oldWait, oldMin, oldMax, oldPoll
	})
}

// scriptedCore answers Events from a function and records the calls.
type scriptedCore struct {
	Core
	mu    sync.Mutex
	calls []int64
	fn    func(after int64, n int) ([]modproto.Event, error)
}

func (c *scriptedCore) Events(_ context.Context, after int64, _ []string, _ time.Duration) ([]modproto.Event, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, after)
	return c.fn(after, len(c.calls))
}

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

func ev(seq int64) modproto.Event { return modproto.Event{Seq: seq, Type: modproto.EventAgentCreated} }

func runFollow(t *testing.T, core Core, cur *cursorStore, handle func(modproto.Event) error, onExpired func() error) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- FollowEvents(ctx, core, nil, cur.load, handle, cur.save, onExpired)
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

func TestFollowEventsRedeliversAfterHandlerError(t *testing.T) {
	fastFollow(t)
	core := &scriptedCore{fn: func(after int64, _ int) ([]modproto.Event, error) {
		var out []modproto.Event
		for s := after + 1; s <= 3; s++ {
			out = append(out, ev(s))
		}
		return out, nil
	}}
	cur := &cursorStore{}
	var mu sync.Mutex
	var seen []int64
	failed := false
	stop := runFollow(t, core, cur, func(e modproto.Event) error {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, e.Seq)
		if e.Seq == 2 && !failed {
			failed = true
			return errors.New("transient")
		}
		return nil
	}, func() error { return errors.New("unexpected onExpired") })
	if !waitFor(5*time.Second, func() bool { return cur.get() == 3 }) {
		t.Fatalf("cursor = %d, seen = %v", cur.get(), seen)
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	want := []int64{1, 2, 2, 3}
	if len(seen) < len(want) {
		t.Fatalf("seen = %v, want %v", seen, want)
	}
	for i, s := range want {
		if seen[i] != s {
			t.Fatalf("seen = %v, want prefix %v (event 2 redelivered, 1 not)", seen, want)
		}
	}
}

func TestFollowEventsRedeliversAfterSaveError(t *testing.T) {
	fastFollow(t)
	core := &scriptedCore{fn: func(after int64, _ int) ([]modproto.Event, error) {
		if after < 1 {
			return []modproto.Event{ev(1)}, nil
		}
		return nil, nil
	}}
	var mu sync.Mutex
	handled, saves := 0, 0
	cur := &cursorStore{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- FollowEvents(ctx, core, nil, cur.load,
			func(modproto.Event) error { mu.Lock(); handled++; mu.Unlock(); return nil },
			func(seq int64) error {
				mu.Lock()
				defer mu.Unlock()
				saves++
				if saves == 1 {
					return errors.New("disk full")
				}
				return cur.save(seq)
			}, func() error { return nil })
	}()
	if !waitFor(5*time.Second, func() bool { return cur.get() == 1 }) {
		t.Fatal("event 1 never saved")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if handled != 2 {
		t.Fatalf("handled = %d, want 2 (at-least-once after a failed save)", handled)
	}
}

func TestFollowEventsRetriesUnreachableCore(t *testing.T) {
	fastFollow(t)
	core := &scriptedCore{fn: func(after int64, n int) ([]modproto.Event, error) {
		if n <= 3 {
			return nil, &transportError{err: errors.New("dial unix: no such file")}
		}
		if after < 1 {
			return []modproto.Event{ev(1)}, nil
		}
		return nil, nil
	}}
	cur := &cursorStore{}
	stop := runFollow(t, core, cur, func(modproto.Event) error { return nil }, func() error { return nil })
	if !waitFor(5*time.Second, func() bool { return cur.get() == 1 }) {
		t.Fatal("the follower did not recover from an unreachable core")
	}
	stop()
}

func TestFollowEventsResumesFromCursor(t *testing.T) {
	fastFollow(t)
	core := &scriptedCore{fn: func(after int64, _ int) ([]modproto.Event, error) {
		if after < 11 {
			return []modproto.Event{ev(11)}, nil
		}
		return nil, nil
	}}
	cur := &cursorStore{value: 10}
	stop := runFollow(t, core, cur, func(modproto.Event) error { return nil }, nil)
	if !waitFor(5*time.Second, func() bool { return cur.get() == 11 }) {
		t.Fatal("cursor not advanced")
	}
	stop()
	if core.calls[0] != 10 {
		t.Fatalf("first read after %d, want the loaded cursor 10", core.calls[0])
	}
}

// A recovery whose probe at cursor 0 returns no event (an empty log, or none
// of the follower's types) saves the cursor 0, so the next read does not
// expire again: onExpired runs once while the follower keeps polling.
func TestFollowEventsRecoveryWithoutEventsSavesTheCursor(t *testing.T) {
	fastFollow(t)
	core := &scriptedCore{fn: func(after int64, _ int) ([]modproto.Event, error) {
		if after > 0 {
			return nil, &CoreError{Status: 410, Code: modproto.CodeCursorExpired, FirstSeq: 1}
		}
		return nil, nil
	}}
	cur := &cursorStore{value: 5}
	expired := make(chan struct{}, 100)
	stop := runFollow(t, core, cur, func(modproto.Event) error { return nil },
		func() error { expired <- struct{}{}; return nil })
	if !waitFor(5*time.Second, func() bool {
		core.mu.Lock()
		defer core.mu.Unlock()
		return len(core.calls) >= 10
	}) {
		t.Fatal("the follower stopped polling")
	}
	stop()
	if len(expired) != 1 || cur.get() != 0 {
		t.Fatalf("onExpired ran %d times, cursor %d; want once and the cursor 0 saved", len(expired), cur.get())
	}
}

func TestFollowEventsReturnsLoadError(t *testing.T) {
	want := errors.New("no db")
	err := FollowEvents(context.Background(), &scriptedCore{}, nil,
		func() (int64, error) { return 0, want }, nil, nil, nil)
	if !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
}

func waitFor(timeout time.Duration, ready func() bool) bool {
	for end := time.Now().Add(timeout); time.Now().Before(end); {
		if ready() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return ready()
}
