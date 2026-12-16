package aiproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/ailimits"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// stepClock is a clock a test moves by hand.
type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// limitEvents reads every ai.limit.exhausted event of the log.
func limitEvents(t *testing.T, log *modevents.Log) []modproto.Event {
	t.Helper()
	events, err := log.Read(context.Background(), 0, []string{modproto.EventAILimitExhausted}, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// TestLimitEventsThrottleEachLimitAndValue: two refusals of one value in
// 10 s write one event, a third after 10 s writes a second, another value
// writes its own; each write wakes the readers. The event carries the agent
// and the limit as modproto.AILimitExhausted.
func TestLimitEventsThrottleEachLimitAndValue(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	log := modevents.New(st)
	clock := &stepClock{now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	var notified atomic.Int32
	w := NewLimitEvents(LimitEventsConfig{DB: st.DB, Clock: clock.Now, Notify: func() { notified.Add(1); log.Notify() }})
	hit := ailimits.Hit{Module: "tasks", ID: "task:1", Message: "budget exceeded: task TASK-root",
		Scope: "task:TASK-root", LimitUSD: 1, SpentUSD: 1.5}

	w.Exhausted("dev", "TASK-child", hit)
	w.Wait()
	clock.add(9 * time.Second)
	w.Exhausted("dev", "TASK-child", hit)
	w.Wait()
	if events := limitEvents(t, log); len(events) != 1 {
		t.Fatalf("events after two refusals in 9 s = %+v; want 1", events)
	}
	clock.add(time.Second)
	w.Exhausted("dev", "TASK-child", hit)
	w.Exhausted("ops", "TASK-other", hit)
	w.Wait()
	events := limitEvents(t, log)
	if len(events) != 3 || notified.Load() != 3 {
		t.Fatalf("events = %+v, notified %d; want 3 and 3", events, notified.Load())
	}
	raw, err := json.Marshal(events[0].Data)
	if err != nil {
		t.Fatal(err)
	}
	var data modproto.AILimitExhausted
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	want := modproto.AILimitExhausted{Module: "tasks", Limit: "task:1", Label: "task_id", Value: "TASK-child",
		LimitUSD: 1, SpentUSD: 1.5}
	if events[0].Agent != "dev" || data != want {
		t.Fatalf("event = %+v %+v; want agent dev, %+v", events[0], data, want)
	}
	// The last two writes run concurrently: either may come first.
	if events[1].Agent != "ops" && events[2].Agent != "ops" {
		t.Fatalf("no event of the other value in %+v", events[1:])
	}
}

// TestLimitEventsForgetAFailedWrite: a failed write is logged and forgotten,
// so the next refusal writes it.
func TestLimitEventsForgetAFailedWrite(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	log := modevents.New(st)
	var logs bytes.Buffer
	w := NewLimitEvents(LimitEventsConfig{DB: st.DB, Notify: log.Notify, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	hit := ailimits.Hit{Module: "tasks", ID: "task:1", LimitUSD: 1, SpentUSD: 1}
	if _, err := st.DB.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON module_events BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	w.Exhausted("dev", "TASK-a", hit)
	w.Wait()
	if !bytes.Contains(logs.Bytes(), []byte("refused")) {
		t.Fatalf("log = %q; want the failed write", logs.String())
	}
	if _, err := st.DB.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	w.Exhausted("dev", "TASK-a", hit)
	w.Wait()
	if events := limitEvents(t, log); len(events) != 1 {
		t.Fatalf("events after the failed write = %+v; want the next refusal's", events)
	}
}

// TestLimitEventsDropOldEntries: an entry older than the window is dropped
// when another value is written, so the throttle does not grow without
// bound.
func TestLimitEventsDropOldEntries(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	clock := &stepClock{now: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)}
	w := NewLimitEvents(LimitEventsConfig{DB: st.DB, Clock: clock.Now, Window: time.Second})
	hit := ailimits.Hit{Module: "tasks", ID: "task:1", LimitUSD: 1, SpentUSD: 1}
	for _, v := range []string{"TASK-a", "TASK-b", "TASK-c"} {
		w.Exhausted("dev", v, hit)
	}
	w.Wait()
	clock.add(time.Second)
	w.Exhausted("dev", "TASK-d", hit)
	w.Wait()
	if n := w.throttled(); n != 1 {
		t.Fatalf("throttle entries = %d; want only the new one", n)
	}
}

// TestLimitEventsCloseWaitsAndStopsWrites: Close waits for a write in flight
// and makes every later refusal write nothing.
func TestLimitEventsCloseWaitsAndStopsWrites(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	log := modevents.New(st)
	release := make(chan struct{})
	w := NewLimitEvents(LimitEventsConfig{DB: st.DB, Notify: func() { <-release }})
	hit := ailimits.Hit{Module: "tasks", ID: "task:1", LimitUSD: 1, SpentUSD: 1}
	w.Exhausted("dev", "TASK-a", hit)
	closed := make(chan struct{})
	go func() { w.Close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("Close returned while a write was in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	<-closed
	w.Exhausted("dev", "TASK-b", hit)
	w.Wait()
	if events := limitEvents(t, log); len(events) != 1 || events[0].Data["value"] != "TASK-a" {
		t.Fatalf("events = %+v; want only the one written before Close", events)
	}
}

// throttled is the number of throttle entries.
func (w *LimitEvents) throttled() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.sent)
}

// TestLimitEventsGiveUpOnAHeldWriteConnection: a write that cannot get the
// write connection within the timeout fails like any failed write: it is
// logged and forgotten, so the next refusal writes it.
func TestLimitEventsGiveUpOnAHeldWriteConnection(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	log := modevents.New(st)
	var logs syncLog
	w := NewLimitEvents(LimitEventsConfig{DB: st.DB, Notify: log.Notify, WriteTimeout: 50 * time.Millisecond,
		Log: slog.New(slog.NewTextHandler(&logs, nil))})
	hit := ailimits.Hit{Module: "tasks", ID: "task:1", LimitUSD: 1, SpentUSD: 1}
	held, err := st.DB.Begin() // the store's only write connection
	if err != nil {
		t.Fatal(err)
	}
	w.Exhausted("dev", "TASK-a", hit)
	w.Wait()
	if err := held.Rollback(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "event not written") || !strings.Contains(logs.String(), "deadline exceeded") {
		t.Fatalf("log = %q; want the timed-out write", logs.String())
	}
	w.Exhausted("dev", "TASK-a", hit)
	w.Wait()
	if events := limitEvents(t, log); len(events) != 1 {
		t.Fatalf("events after the timed-out write = %+v; want the next refusal's", events)
	}
}

// syncLog is a log buffer a writer's goroutine writes and the test reads.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncLog) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncLog) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
