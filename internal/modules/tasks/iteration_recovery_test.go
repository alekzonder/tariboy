package tasksmodule

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func TestIterationRecoveryDrainRetriesPendingSave(t *testing.T) {
	t.Parallel()
	c := &scriptedEvents{}
	c.add(finished("worker", "A", "", "completed"))
	cursor := newMemCursor()
	cursor.failSave = 1
	recorder := &iterationRecorder{}
	p, _ := recorder.reader(c, cursor)
	if err := p.Drain(t.Context()); err == nil {
		t.Fatal("expected save failure")
	}
	if err := p.Drain(t.Context()); err == nil || c.reads != 1 {
		t.Errorf("polled past pending save: reads=%d err=%v", c.reads, err)
	}
	cursor.failSave = 0
	drain(t, p)
	if p.saved != 1 || p.generation.Load() != 1 {
		t.Errorf("saved=%d gen=%d", p.saved, p.generation.Load())
	}
	next, _ := recorder.reader(c, cursor)
	drain(t, next)
	if _, ends := recorder.snapshot(); len(ends) != 1 {
		t.Fatalf("ends=%+v", ends)
	}
}

func TestIterationRecoveryDiscardsStaleAnswers(t *testing.T) {
	for _, answer := range []string{"expiry", "empty", "error", "page"} {
		t.Run(answer, func(t *testing.T) {
			h := newPrivateFixture(t)
			r, strict := h.transitionRuntime()
			p := r.iterationEvents
			drain(t, p)
			entered, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			var first atomic.Bool
			var reads atomic.Int32
			p.Core = recoveryEvents{strict, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
				if after == 1 {
					reads.Add(1)
				}
				if first.CompareAndSwap(false, true) {
					close(entered)
					<-release
					switch answer {
					case "expiry":
						return nil, &modkit.CoreError{Status: 410, Code: modproto.CodeCursorExpired, FirstSeq: 11}
					case "error":
						return nil, errors.New("old failure")
					case "page":
						e := changed("old", "start")
						e.Seq = 99
						return []modproto.Event{e}, nil
					}
					return []modproto.Event{}, nil
				}
				return strict.Events(ctx, after, types, wait)
			}}
			done := make(chan error, 1)
			go func() { done <- p.Drain(t.Context()) }()
			awaitRecovery(t, entered)
			h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{"reason":"start"}')`)
			drain(t, p)
			reads.Store(0)
			resume()
			if err := awaitRecovery(t, done); err != nil || p.saved != 1 || reads.Load() == 0 {
				t.Fatalf("saved=%d fresh=%d err=%v", p.saved, reads.Load(), err)
			}
		})
	}
}

type retryingCursor struct {
	cursor EventCursor
	calls  atomic.Int32
}

func (c *retryingCursor) EventCursor(name string) (int64, error) {
	if c.calls.Add(1) == 1 {
		return 0, errors.New("initial load failed")
	}
	return c.cursor.EventCursor(name)
}

func (c *retryingCursor) SaveEventCursor(name string, seq int64) error {
	return c.cursor.SaveEventCursor(name, seq)
}

func TestIterationRecoveryRunAndDrain(t *testing.T) {
	h := newPrivateFixture(t)
	r, strict := h.transitionRuntime()
	p := r.iterationEvents
	retry := &retryingCursor{cursor: p.Cursor}
	p.Cursor = retry
	entered, release, next := make(chan struct{}), make(chan struct{}), make(chan int64, 1)
	var blocked atomic.Bool
	p.Core = recoveryEvents{strict, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
		if wait == 0 {
			return strict.Events(ctx, after, types, wait)
		}
		if wait != 25*time.Second {
			t.Errorf("wait=%v", wait)
		}
		if blocked.CompareAndSwap(false, true) {
			close(entered)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
			}
			return nil, &modkit.CoreError{Status: 410, Code: modproto.CodeCursorExpired, FirstSeq: 1}
		}
		next <- after
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("Run did not reach poll")
	}
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{"reason":"start"}')`)
	drain(t, p)
	close(release)
	select {
	case after := <-next:
		if after != 1 {
			t.Errorf("next after=%d", after)
		}
	case <-ctx.Done():
		t.Fatal("Run discarded progress")
	}
	cancel()
	if err := awaitRecovery(t, done); err != nil || p.saved != 1 || retry.calls.Load() != 2 {
		t.Fatalf("Run=%v saved=%d loads=%d", err, p.saved, retry.calls.Load())
	}
}

func TestIterationRecoveryDiscardPreloadAtSameCursor(t *testing.T) {
	h := newPrivateFixture(t)
	r, _ := h.transitionRuntime()
	p := r.iterationEvents
	drain(t, p)
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{"reason":"start"}')`)
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	var prepared, completed atomic.Int32
	p.Prepare = func(ctx context.Context, e modproto.Event, gen uint64) (func() error, error) {
		n := prepared.Add(1)
		if n == 1 {
			close(entered)
			<-release
		}
		return func() error { completed.Store(n); return nil }, nil
	}
	done := make(chan error, 1)
	go func() { done <- p.Drain(t.Context()) }()
	awaitRecovery(t, entered)
	h.seed("DELETE FROM module_events;UPDATE sqlite_sequence SET seq=0 WHERE name='module_events'")
	if err := p.recoverGoals(t.Context()); err != nil {
		t.Fatal(err)
	}
	resume()
	if err := awaitRecovery(t, done); err != nil || p.saved != 0 || completed.Load() != 0 {
		t.Errorf("saved=%d completion=%d err=%v", p.saved, completed.Load(), err)
	}
}

func TestIterationRecoveryWaiterAndWriters(t *testing.T) {
	h := newPrivateFixture(t)
	r, _ := h.transitionRuntime()
	p := r.iterationEvents
	var reads atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	h.project = func(views []modproto.AgentView) ([]modproto.AgentView, error) {
		if reads.Add(1) == 1 {
			close(entered)
			<-release
		}
		return views, nil
	}
	done := make(chan error, 1)
	go func() { done <- p.Drain(t.Context()) }()
	awaitRecovery(t, entered)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for _, db := range []*sql.DB{h.core.DB, h.db.writer} {
		if _, err := db.ExecContext(ctx, "CREATE TEMP TABLE probe_owner_sweep(id INTEGER)"); err != nil {
			t.Error(err)
		}
	}
	waiting := make(chan struct{})
	waited := make(chan error, 1)
	go func() { _, err := p.privateStep(ctx, 0, waiting, false); waited <- err }()
	select {
	case <-waiting:
	case <-ctx.Done():
		t.Error("application lock held during sweep")
	}
	cancel()
	if err := awaitRecovery(t, waited); !errors.Is(err, context.Canceled) {
		t.Errorf("waiter: %v", err)
	}
	resume()
	if err := awaitRecovery(t, done); err != nil || reads.Load() != 2 {
		t.Fatalf("reads=%d err=%v", reads.Load(), err)
	}
}

func TestIterationRecoveryPendingPrivateSave(t *testing.T) {
	h := newPrivateFixture(t)
	r, strict := h.transitionRuntime()
	p := r.iterationEvents
	drain(t, p)
	h.seed(`INSERT INTO module_events(type,agent,ts,data) VALUES ('agent.changed','worker','2026-09-03T11:58:00Z','{"reason":"start"}')`)
	h.privateExec("CREATE TRIGGER reject_progress BEFORE INSERT ON task_event_cursor WHEN new.seq=1 BEGIN SELECT RAISE(FAIL,'save failed'); END")
	if err := p.Drain(t.Context()); err == nil || p.saved != 0 || p.applied != 1 {
		t.Fatalf("advance: %v", err)
	}
	p.Core = recoveryEvents{strict, func(ctx context.Context, after int64, types []string, wait time.Duration) ([]modproto.Event, error) {
		if p.saved != 1 {
			t.Error("polled before saving")
		}
		return strict.Events(ctx, after, types, wait)
	}}
	if err := p.Drain(t.Context()); err == nil {
		t.Error("ignored pending save failure")
	}
	h.privateExec("DROP TRIGGER reject_progress")
	drain(t, p)
	checkSchemaRows(t, h.db.reader, "SELECT seq FROM task_event_cursor WHERE name='iteration'", "1")
}
