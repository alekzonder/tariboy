package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// scriptedEvents is a core whose event log the test writes. A read after a
// cursor below first-1 answers cursor_expired; fail is the error of the next
// read, once. A read with a wait and nothing to return waits a little, as
// the long poll does. With drainOnly, a read with a wait (Run's) returns
// nothing, so only a drain applies the events; waitReads counts those reads.
type scriptedEvents struct {
	modkit.Core
	mu        sync.Mutex
	log       []modproto.Event
	first     int64
	fail      error
	reads     int
	afters    []int64
	drainOnly bool
	waitReads int
}

func (c *scriptedEvents) add(events ...modproto.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range events {
		e.Seq = int64(len(c.log)) + 1
		c.log = append(c.log, e)
	}
}

func (c *scriptedEvents) failNext(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = err
}

func (c *scriptedEvents) Events(ctx context.Context, after int64, _ []string, wait time.Duration) ([]modproto.Event, error) {
	c.mu.Lock()
	c.reads++
	c.afters = append(c.afters, after)
	if err := c.fail; err != nil {
		c.fail = nil
		c.mu.Unlock()
		return nil, err
	}
	if c.first > 1 && after < c.first-1 {
		first := c.first
		c.mu.Unlock()
		return nil, &modkit.CoreError{Status: 410, Code: modproto.CodeCursorExpired, Msg: "expired", FirstSeq: first}
	}
	var out []modproto.Event
	for _, e := range c.log {
		if e.Seq > after && e.Seq >= c.first {
			out = append(out, e)
		}
	}
	if wait > 0 {
		c.waitReads++
		if c.drainOnly {
			out = nil
		}
	}
	c.mu.Unlock()
	if len(out) == 0 && wait > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
	}
	return out, nil
}

// memCursor is the cursor store: saves are recorded, and failSave makes the
// save of one sequence number fail.
type memCursor struct {
	mu       sync.Mutex
	seq      map[string]int64
	saves    []int64
	failSave int64
}

func newMemCursor() *memCursor { return &memCursor{seq: map[string]int64{}} }

func (m *memCursor) EventCursor(name string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq[name], nil
}

func (m *memCursor) SaveEventCursor(name string, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != "iteration" {
		return fmt.Errorf("cursor %q; want iteration", name)
	}
	if seq == m.failSave {
		return errors.New("disk full")
	}
	m.seq[name] = seq
	m.saves = append(m.saves, seq)
	return nil
}

func (m *memCursor) state() (int64, []int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq["iteration"], slices.Clone(m.saves)
}

// iterationRecorder records the calls of the reader's callbacks in order.
type iterationRecorder struct {
	mu    sync.Mutex
	calls []string
	ends  []tasks.IterationEnd
	// endErr is End's answer for an end.
	endErr func(tasks.IterationEnd) error
}

func (r *iterationRecorder) note(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *iterationRecorder) snapshot() ([]string, []tasks.IterationEnd) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls), slices.Clone(r.ends)
}

// reader returns an IterationEvents over core and cursor whose callbacks
// record into r, and the log it writes.
func (r *iterationRecorder) reader(core modkit.Core, cursor EventCursor) (*IterationEvents, *syncBuffer) {
	logs := &syncBuffer{}
	return &IterationEvents{
		Core:   core,
		Cursor: cursor,
		End: func(_ context.Context, end tasks.IterationEnd) error {
			r.mu.Lock()
			r.calls = append(r.calls, "end "+end.IterationID)
			r.ends = append(r.ends, end)
			fail := r.endErr
			r.mu.Unlock()
			if fail != nil {
				return fail(end)
			}
			return nil
		},
		Completed: func(agent, iterationID string) { r.note("completed " + agent + " " + iterationID) },
		Changed:   func() { r.note("changed") },
		Resync:    func() { r.note("resync") },
		Log:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}, logs
}

func finished(agent, iteration, focus, status string) modproto.Event {
	return modproto.Event{Type: modproto.EventIterationFinished, Agent: agent, Data: map[string]any{
		"iteration": iteration, "focus_key": focus, "prepared_at": "2026-12-09T10:00:00.5Z",
		"finished_at": "2026-12-09T10:05:00.000000001Z", "status": status}}
}

func changed(agent, reason string) modproto.Event {
	return modproto.Event{Type: modproto.EventAgentChanged, Agent: agent, Data: map[string]any{"reason": reason}}
}

func drain(t *testing.T, p *IterationEvents) {
	t.Helper()
	if err := p.Drain(context.Background()); err != nil {
		t.Fatalf("Drain = %v", err)
	}
}

// TestIterationEventsAppliesAFinishedIteration: an iteration.finished event
// becomes the end of that iteration, recorded before the Goal reconcile and
// the wake; one without a focus key is passed on too and is never a harness
// error.
func TestIterationEventsAppliesAFinishedIteration(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "DEV-1", "harness_error"), finished("dev-2", "it-2", "", "harness_error"),
		finished("dev-1", "it-3", "DEV-1", "completed"))
	r := &iterationRecorder{}
	p, _ := r.reader(core, newMemCursor())
	drain(t, p)
	calls, ends := r.snapshot()
	want := []string{"end it-1", "completed dev-1 it-1", "end it-2", "completed dev-2 it-2", "end it-3", "completed dev-1 it-3"}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %q; want %q", calls, want)
	}
	started := time.Date(2026, 12, 9, 10, 0, 0, 500_000_000, time.UTC)
	ended := time.Date(2026, 12, 9, 10, 5, 0, 1, time.UTC)
	wantEnds := []tasks.IterationEnd{
		{SourceSeq: 1, Agent: "dev-1", IterationID: "it-1", GoalTaskKey: "DEV-1", StartedAt: started, FinishedAt: ended, HarnessError: true},
		{SourceSeq: 2, Agent: "dev-2", IterationID: "it-2", StartedAt: started, FinishedAt: ended},
		{SourceSeq: 3, Agent: "dev-1", IterationID: "it-3", GoalTaskKey: "DEV-1", StartedAt: started, FinishedAt: ended},
	}
	for i, end := range ends {
		w := wantEnds[i]
		if end.SourceSeq != w.SourceSeq || end.Agent != w.Agent || end.IterationID != w.IterationID || end.GoalTaskKey != w.GoalTaskKey ||
			!end.StartedAt.Equal(w.StartedAt) || !end.FinishedAt.Equal(w.FinishedAt) || end.HarnessError != w.HarnessError {
			t.Fatalf("end %d = %+v; want %+v", i, end, w)
		}
	}
}

// TestIterationEventsWithoutAPreparedMomentStartAtZero: an event without
// prepared_at gives a zero StartedAt.
func TestIterationEventsWithoutAPreparedMomentStartAtZero(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	e := finished("dev-1", "it-1", "DEV-1", "completed")
	delete(e.Data, "prepared_at")
	core.add(e)
	r := &iterationRecorder{}
	p, _ := r.reader(core, newMemCursor())
	drain(t, p)
	if _, ends := r.snapshot(); len(ends) != 1 || !ends[0].StartedAt.IsZero() || ends[0].FinishedAt.IsZero() {
		t.Fatalf("ends = %+v; want one with a zero start", ends)
	}
}

// TestIterationEventsLogsAnEndError: a failed record of an end is logged,
// at Debug when only the mail was unreachable and at Warn otherwise, and
// the Goal reconcile still runs and the cursor moves on.
func TestIterationEventsLogsAnEndError(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "DEV-1", "completed"), finished("dev-1", "it-2", "DEV-2", "completed"))
	cursor := newMemCursor()
	r := &iterationRecorder{endErr: func(end tasks.IterationEnd) error {
		if end.IterationID == "it-1" {
			return errors.Join(modkit.ErrCoreNotReady, fmt.Errorf("close: %w", modkit.ErrCoreNotReady))
		}
		return errors.Join(modkit.ErrCoreNotReady, errors.New("database is locked"))
	}}
	p, logs := r.reader(core, cursor)
	drain(t, p)
	calls, _ := r.snapshot()
	if want := []string{"end it-1", "completed dev-1 it-1", "end it-2", "completed dev-1 it-2"}; !slices.Equal(calls, want) {
		t.Fatalf("calls = %q; want %q", calls, want)
	}
	if seq, _ := cursor.state(); seq != 2 {
		t.Fatalf("cursor = %d; want 2", seq)
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("log = %q; want two lines", logs.String())
	}
	for i, want := range []string{"level=DEBUG msg=\"record iteration end\" agent=dev-1 id=it-1 goal=DEV-1",
		"level=WARN msg=\"record iteration end\" agent=dev-1 id=it-2 goal=DEV-2"} {
		if !strings.Contains(lines[i], want) || !strings.Contains(lines[i], "err=") {
			t.Fatalf("log line %d = %q; want %q and the error", i, lines[i], want)
		}
	}
}

// TestIterationEventsAgentChangedWakes: agent.changed calls Changed and
// nothing else; an event of unknown shape is skipped with one warning.
func TestIterationEventsAgentChangedWakes(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(changed("dev-1", modproto.ChangedStart),
		modproto.Event{Type: modproto.EventIterationFinished, Agent: "dev-1", Data: map[string]any{"iteration": 7}},
		modproto.Event{Type: modproto.EventAgentChanged, Agent: "dev-1", Data: map[string]any{"reason": []int{1}}})
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, logs := r.reader(core, cursor)
	drain(t, p)
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"changed"}) {
		t.Fatalf("calls = %q; want one changed", calls)
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 2 || !strings.Contains(logs.String(), "seq=2") ||
		!strings.Contains(logs.String(), "seq=3") {
		t.Fatalf("log = %q; want one warning for each event of unknown shape", logs.String())
	}
	if seq, _ := cursor.state(); seq != 3 {
		t.Fatalf("cursor = %d; want 3, past the skipped events", seq)
	}
}

// TestIterationEventsDrainAppliesThePendingEvents: Drain applies the events
// after the cursor in order, saves the cursor after each and returns after
// the empty read; an error of a read is returned and the cursor keeps the
// last applied event.
func TestIterationEventsDrainAppliesThePendingEvents(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "", "completed"), changed("dev-1", modproto.ChangedStop),
		finished("dev-1", "it-2", "", "completed"))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor)
	drain(t, p)
	if seq, saves := cursor.state(); seq != 3 || !slices.Equal(saves, []int64{1, 2, 3}) {
		t.Fatalf("cursor = %d, saves %v; want 3 after 1, 2, 3", seq, saves)
	}
	core.mu.Lock()
	afters := slices.Clone(core.afters)
	core.mu.Unlock()
	if !slices.Equal(afters, []int64{0, 3}) {
		t.Fatalf("reads after %v; want 0, then the empty read after 3", afters)
	}
	core.add(changed("dev-1", modproto.ChangedConfig))
	core.failNext(modkit.ErrCoreNotReady)
	if err := p.Drain(context.Background()); !errors.Is(err, modkit.ErrCoreNotReady) {
		t.Fatalf("Drain = %v; want the read's error", err)
	}
	if seq, _ := cursor.state(); seq != 3 {
		t.Fatalf("cursor after a failed read = %d; want 3", seq)
	}
	drain(t, p)
	if calls, _ := r.snapshot(); len(calls) != 6 || calls[5] != "changed" {
		t.Fatalf("calls = %q; want the event after the failed read applied once", calls)
	}
}

// TestIterationEventsDrainAndRunApplyEachEventOnce: Run and concurrent
// Drain calls apply every event exactly once, in sequence order, and the
// saved cursor never moves back.
func TestIterationEventsDrainAndRunApplyEachEventOnce(t *testing.T) {
	t.Parallel()
	const total = 200
	core := &scriptedEvents{}
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				n := i*10 + j + 1
				core.add(finished("dev-1", fmt.Sprintf("it-%03d", n), "", "completed"))
				if err := p.Drain(ctx); err != nil {
					t.Errorf("Drain = %v", err)
				}
			}
		}()
	}
	wg.Wait()
	if !testutil.WaitFor(10*time.Second, func() bool { seq, _ := cursor.state(); return seq == total }) {
		seq, _ := cursor.state()
		t.Fatalf("cursor = %d; want %d", seq, total)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	_, ends := r.snapshot()
	core.mu.Lock()
	log := slices.Clone(core.log)
	core.mu.Unlock()
	if len(ends) != total {
		t.Fatalf("applied %d ends; want %d", len(ends), total)
	}
	for i, end := range ends {
		if want := log[i].Data["iteration"]; end.IterationID != want {
			t.Fatalf("end %d = %s; want %v: each event once, in sequence order", i, end.IterationID, want)
		}
	}
	_, saves := cursor.state()
	for i := 1; i < len(saves); i++ {
		if saves[i] <= saves[i-1] {
			t.Fatalf("saves %v move back at %d", saves, i)
		}
	}
}

// TestIterationEventsAnEventDeliveredAgainCountsOnce: when the save of the
// last applied event failed, a new reader over the same cursor applies the
// event again, and with the real task service the visit counts one idle
// iteration.
func TestIterationEventsAnEventDeliveredAgainCountsOnce(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	task := e.workflowTask(t, "DEV-1", "Build", "")
	core := &scriptedEvents{}
	at := func(m int) string { return store.FormatTime(prepareAt.Add(time.Duration(m) * time.Minute)) }
	core.add(modproto.Event{Type: modproto.EventIterationFinished, Agent: prepareAgent, Data: map[string]any{
		"iteration": "it-1", "focus_key": task.Key, "prepared_at": prepareAt.Add(time.Minute).Format(time.RFC3339Nano),
		"finished_at": at(2), "status": "completed"}})
	cursor := newMemCursor()
	cursor.failSave = 1
	var ends int
	var mu sync.Mutex
	newReader := func() *IterationEvents {
		return &IterationEvents{Core: core, Cursor: cursor, Log: e.log,
			End: func(ctx context.Context, end tasks.IterationEnd) error {
				mu.Lock()
				ends++
				mu.Unlock()
				return e.svc.RecordIterationEnd(ctx, end)
			}}
	}
	if err := newReader().Drain(context.Background()); err == nil {
		t.Fatal("Drain hid the failed save")
	}
	cursor.mu.Lock()
	cursor.failSave = 0
	cursor.mu.Unlock()
	drain(t, newReader())
	if ends != 2 {
		t.Fatalf("End ran %d times; want the event applied again after the restart", ends)
	}
	var idle int
	if err := e.st.DB.QueryRow(`SELECT idle_iterations FROM task_status_visits WHERE task_id = ? AND left_at = ''`,
		task.ID).Scan(&idle); err != nil {
		t.Fatal(err)
	}
	if idle != 1 {
		t.Fatalf("idle iterations = %d; want one for one iteration delivered twice", idle)
	}
}

// TestIterationEventsRunResyncsAnExpiredCursor: Run at an expired cursor
// calls Resync once, warns once and goes on from first_seq - 1; Drain at an
// expired cursor returns the error and does not resync.
func TestIterationEventsRunResyncsAnExpiredCursor(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(changed("dev-1", modproto.ChangedStart), changed("dev-1", modproto.ChangedStop),
		changed("dev-1", modproto.ChangedRestart), finished("dev-1", "it-4", "", "completed"))
	core.first = 4
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, logs := r.reader(core, cursor)
	if err := p.Drain(context.Background()); !modkit.IsCursorExpired(err) {
		t.Fatalf("Drain = %v; want cursor_expired", err)
	}
	if calls, _ := r.snapshot(); len(calls) != 0 {
		t.Fatalf("calls after Drain = %q; want none", calls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	if !testutil.WaitFor(10*time.Second, func() bool { seq, _ := cursor.state(); return seq == 4 }) {
		seq, _ := cursor.state()
		t.Fatalf("cursor = %d; want 4", seq)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"resync", "end it-4", "completed dev-1 it-4"}) {
		t.Fatalf("calls = %q; want one resync, then the next event", calls)
	}
	if n := strings.Count(logs.String(), "level=WARN"); n != 1 {
		t.Fatalf("log = %q; want one warning", logs.String())
	}
	if _, saves := cursor.state(); !slices.Equal(saves, []int64{3, 4}) {
		t.Fatalf("saves = %v; want first_seq - 1, then 4", saves)
	}
}

// TestIterationEventsRunStopsInsideEnd: when ctx ends while an end is
// recorded, the event is not saved and Run returns nil.
func TestIterationEventsRunStopsInsideEnd(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "DEV-1", "completed"))
	cursor := newMemCursor()
	ctx, cancel := context.WithCancel(context.Background())
	r := &iterationRecorder{}
	r.endErr = func(tasks.IterationEnd) error {
		cancel()
		return context.Canceled
	}
	p, _ := r.reader(core, cursor)
	if err := p.Run(ctx); err != nil {
		t.Fatalf("Run = %v; want nil", err)
	}
	if seq, saves := cursor.state(); seq != 0 || len(saves) != 0 {
		t.Fatalf("cursor = %d, saves %v; want nothing saved", seq, saves)
	}
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"end it-1"}) {
		t.Fatalf("calls = %q; want only the interrupted end", calls)
	}
}

// TestIterationEventsDrainWaitsForTheReaderWithinItsContext: while another
// drain is held inside Completed, a Drain whose context ends first returns
// an error wrapping the context's and applies nothing; once Completed is
// released, every event is applied exactly once.
func TestIterationEventsDrainWaitsForTheReaderWithinItsContext(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "", "completed"), finished("dev-1", "it-2", "", "completed"))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	p.Completed = func(agent, iterationID string) {
		r.note("completed " + agent + " " + iterationID)
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	first := make(chan error, 1)
	go func() { first <- p.Drain(context.Background()) }()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	waited := make(chan error, 1)
	go func() { waited <- p.Drain(ctx) }()
	select {
	case err := <-waited:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Drain = %v; want an error wrapping the deadline", err)
		}
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Drain waited for the reader past its context")
	}
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"end it-1", "completed dev-1 it-1"}) {
		t.Fatalf("calls = %q; want only the held drain's", calls)
	}

	close(release)
	if err := <-first; err != nil {
		t.Fatalf("held Drain = %v", err)
	}
	drain(t, p)
	want := []string{"end it-1", "completed dev-1 it-1", "end it-2", "completed dev-1 it-2"}
	if calls, _ := r.snapshot(); !slices.Equal(calls, want) {
		t.Fatalf("calls = %q; want %q, each event once", calls, want)
	}
	if seq, _ := cursor.state(); seq != 2 {
		t.Fatalf("cursor = %d; want 2", seq)
	}
}

// holdCompleted makes the first Completed of p wait, after it is recorded,
// until release is closed; entered is closed when it starts to wait.
func holdCompleted(r *iterationRecorder, p *IterationEvents) (entered, release chan struct{}) {
	entered, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	p.Completed = func(agent, iterationID string) {
		r.note("completed " + agent + " " + iterationID)
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	return entered, release
}

// drainWithin runs p.Drain(ctx) and returns its error; a drain that has not
// returned after five seconds fails the test, after release is closed so the
// held callback ends.
func drainWithin(ctx context.Context, t *testing.T, p *IterationEvents, release chan struct{}) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.Drain(ctx) }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("Drain did not return at its deadline")
		return nil
	}
}

// TestIterationEventsADrainReturnsAtItsDeadline: a drain that is itself the
// applier and is held inside Completed returns at its deadline with an error
// wrapping it; the application goes on in the background, applies the held
// event once, saves the cursor past it and applies the following events in
// order; once it has ended, no goroutine is left behind.
//
// Not parallel: it compares the number of goroutines of the process.
func TestIterationEventsADrainReturnsAtItsDeadline(t *testing.T) {
	baseline := runtime.NumGoroutine()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "", "completed"), finished("dev-2", "it-2", "", "completed"),
		changed("dev-1", modproto.ChangedStop))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor)
	entered, release := holdCompleted(r, p)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := drainWithin(ctx, t, p, release)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("Drain = %v; want an error wrapping the deadline", err)
	}
	<-entered
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"end it-1", "completed dev-1 it-1"}) {
		close(release)
		t.Fatalf("calls at the deadline = %q; want the held end only", calls)
	}
	if seq, _ := cursor.state(); seq != 0 {
		close(release)
		t.Fatalf("cursor at the deadline = %d; want 0: the held event is not applied yet", seq)
	}
	close(release)
	if !testutil.WaitFor(5*time.Second, func() bool { seq, _ := cursor.state(); return seq == 3 }) {
		seq, _ := cursor.state()
		t.Fatalf("cursor = %d; want 3 after the background application", seq)
	}
	want := []string{"end it-1", "completed dev-1 it-1", "end it-2", "completed dev-2 it-2", "changed"}
	if calls, _ := r.snapshot(); !slices.Equal(calls, want) {
		t.Fatalf("calls = %q; want %q, each event once and in order", calls, want)
	}
	if _, saves := cursor.state(); !slices.Equal(saves, []int64{1, 2, 3}) {
		t.Fatalf("saves = %v; want 1, 2, 3", saves)
	}
	drain(t, p)
	if !testutil.WaitFor(5*time.Second, func() bool { return runtime.NumGoroutine() <= baseline }) {
		t.Fatalf("goroutines = %d; want at most %d once the application ended", runtime.NumGoroutine(), baseline)
	}
}

// TestIterationEventsADrainWaitsForABackgroundApplication: while the
// application an earlier drain left in the background holds the reader, a
// second drain returns its lock-wait error at its own deadline and applies
// nothing, and Run, started meanwhile, applies no event a second time.
func TestIterationEventsADrainWaitsForABackgroundApplication(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "", "completed"), finished("dev-1", "it-2", "", "completed"))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor)
	entered, release := holdCompleted(r, p)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := drainWithin(ctx, t, p, release); !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("first Drain = %v; want the deadline", err)
	}
	<-entered
	runCtx, stop := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- p.Run(runCtx) }()
	second, cancelSecond := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelSecond()
	err := drainWithin(second, t, p, release)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "wait for the iteration events reader") {
		close(release)
		t.Fatalf("second Drain = %v; want the lock wait's deadline", err)
	}
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"end it-1", "completed dev-1 it-1"}) {
		close(release)
		t.Fatalf("calls = %q; want only the held application's", calls)
	}
	close(release)
	core.add(finished("dev-1", "it-3", "", "completed"))
	if !testutil.WaitFor(5*time.Second, func() bool { seq, _ := cursor.state(); return seq == 3 }) {
		seq, _ := cursor.state()
		t.Fatalf("cursor = %d; want 3", seq)
	}
	stop()
	if err := <-ran; err != nil {
		t.Fatalf("Run = %v", err)
	}
	want := []string{"end it-1", "completed dev-1 it-1", "end it-2", "completed dev-1 it-2", "end it-3", "completed dev-1 it-3"}
	if calls, _ := r.snapshot(); !slices.Equal(calls, want) {
		t.Fatalf("calls = %q; want %q, each event once", calls, want)
	}
}

// TestIterationEventsADrainDoesNotInterruptEnd: the deadline of the drain
// that started an application does not interrupt End; the application ends
// with its event applied once and saved.
func TestIterationEventsADrainDoesNotInterruptEnd(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "DEV-1", "completed"))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	release := make(chan struct{})
	r.endErr = func(tasks.IterationEnd) error {
		<-release
		return nil
	}
	p, _ := r.reader(core, cursor)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := drainWithin(ctx, t, p, release); !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("Drain = %v; want the deadline", err)
	}
	close(release)
	if !testutil.WaitFor(5*time.Second, func() bool { seq, _ := cursor.state(); return seq == 1 }) {
		seq, _ := cursor.state()
		t.Fatalf("cursor = %d; want 1", seq)
	}
	drain(t, p)
	if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"end it-1", "completed dev-1 it-1"}) {
		t.Fatalf("calls = %q; want the end applied once", calls)
	}
}

// TestIterationEventsTheReaderLifetimeEndsInsideEnd: a drain's application
// runs under the context Run was started with, not under the drain's. When
// that context ends while End records the end, the event is not saved, a new
// reader over the same cursor applies it again, and with the real task
// service the visit counts one idle iteration.
func TestIterationEventsTheReaderLifetimeEndsInsideEnd(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	task := e.workflowTask(t, "DEV-1", "Build", "")
	core := &scriptedEvents{drainOnly: true}
	cursor := newMemCursor()
	entered, returned := make(chan struct{}), make(chan struct{})
	var ends int
	var mu sync.Mutex
	newReader := func() *IterationEvents {
		return &IterationEvents{Core: core, Cursor: cursor, Log: e.log,
			End: func(ctx context.Context, end tasks.IterationEnd) error {
				mu.Lock()
				ends++
				first := ends == 1
				mu.Unlock()
				err := e.svc.RecordIterationEnd(ctx, end)
				if !first {
					return err
				}
				close(entered)
				<-ctx.Done()
				close(returned)
				return ctx.Err()
			}}
	}
	p := newReader()
	lifetime, stop := context.WithCancel(context.Background())
	defer stop()
	ran := make(chan error, 1)
	go func() { ran <- p.Run(lifetime) }()
	if !testutil.WaitFor(5*time.Second, func() bool { core.mu.Lock(); defer core.mu.Unlock(); return core.waitReads > 0 }) {
		t.Fatal("Run did not start to follow the log")
	}
	core.add(modproto.Event{Type: modproto.EventIterationFinished, Agent: prepareAgent, Data: map[string]any{
		"iteration": "it-1", "focus_key": task.Key, "prepared_at": prepareAt.Add(time.Minute).Format(time.RFC3339Nano),
		"finished_at": store.FormatTime(prepareAt.Add(2 * time.Minute)), "status": "completed"}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := p.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Drain = %v; want the deadline", err)
	}
	<-entered
	select {
	case <-returned:
		t.Fatal("End saw the drain's deadline; want the reader's lifetime")
	case <-time.After(50 * time.Millisecond):
	}
	stop()
	if err := <-ran; err != nil {
		t.Fatalf("Run = %v", err)
	}
	<-returned
	if seq, saves := cursor.state(); seq != 0 || len(saves) != 0 {
		t.Fatalf("cursor = %d, saves %v; want nothing saved", seq, saves)
	}
	drain(t, newReader())
	mu.Lock()
	n := ends
	mu.Unlock()
	if n != 2 {
		t.Fatalf("End ran %d times; want the event applied again by the next reader", n)
	}
	var idle int
	if err := e.st.DB.QueryRow(`SELECT idle_iterations FROM task_status_visits WHERE task_id = ? AND left_at = ''`,
		task.ID).Scan(&idle); err != nil {
		t.Fatal(err)
	}
	if idle != 1 {
		t.Fatalf("idle iterations = %d; want one for one iteration applied twice", idle)
	}
}

// --- Prepare-before-lock application (Task 4) ---

func configChanged(agent string, enabled bool, revision uint64) modproto.Event {
	return modproto.Event{Type: modproto.EventAgentConfigChanged, Agent: agent, Data: map[string]any{
		"field": "goal_enabled", "enabled": enabled, "goal_config_revision": float64(revision)}}
}

type prepareCall struct {
	n   int
	seq int64
	gen uint64
}

type prepareFake struct {
	mu        sync.Mutex
	calls     []prepareCall
	completes []string
	hook      func(n int, e modproto.Event, gen uint64)
	// prepareErrs and completeErrs are keyed by event type.
	prepareErrs  map[string]error
	completeErrs map[string]error
}

func (f *prepareFake) prepare(_ context.Context, e modproto.Event, gen uint64) (func() error, error) {
	f.mu.Lock()
	n := len(f.calls) + 1
	f.calls = append(f.calls, prepareCall{n: n, seq: e.Seq, gen: gen})
	hook := f.hook
	perr := f.prepareErrs[e.Type]
	cerr := f.completeErrs[e.Type]
	f.mu.Unlock()
	if hook != nil {
		hook(n, e, gen)
	}
	if perr != nil {
		return nil, perr
	}
	label := fmt.Sprintf("complete %s#%d", e.Type, n)
	return func() error {
		f.mu.Lock()
		f.completes = append(f.completes, label)
		f.mu.Unlock()
		return cerr
	}, nil
}

func (f *prepareFake) snapshot() ([]prepareCall, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), slices.Clone(f.completes)
}

func (f *prepareFake) setErrs(prepare, complete map[string]error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepareErrs, f.completeErrs = prepare, complete
}

func readerWithPrepare(r *iterationRecorder, core modkit.Core, cursor EventCursor, pf *prepareFake) (*IterationEvents, *syncBuffer) {
	p, logs := r.reader(core, cursor)
	p.Prepare = pf.prepare
	return p, logs
}

func loadReader(t *testing.T, p *IterationEvents) {
	t.Helper()
	if err := p.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer p.release()
	if err := p.loadLocked(); err != nil {
		t.Fatal(err)
	}
}

// A blocked projection loader runs before the application lock: the drain
// returns at its deadline, the lock is free meanwhile, and the background
// application finishes under the lock once the loader returns.
func TestIterationEventsPrepareRunsBeforeLockWithBlockedLoader(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(finished("dev-1", "it-1", "", "completed"))
	r := &iterationRecorder{}
	pf := &prepareFake{}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	pf.hook = func(n int, _ modproto.Event, _ uint64) {
		if n == 1 {
			once.Do(func() { close(entered) })
			<-release
		}
	}
	cursor := newMemCursor()
	p, _ := readerWithPrepare(r, core, cursor, pf)
	p.Completed = func(agent, iterationID string) { r.note("legacy completed") }

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := p.Drain(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Drain = %v; want the deadline while the loader is blocked", err)
	}
	<-entered
	if err := p.acquire(context.Background()); err != nil {
		t.Fatalf("lock is held while the loader is blocked: %v", err)
	}
	p.release()
	close(release)
	if !testutil.WaitFor(5*time.Second, func() bool { seq, _ := cursor.state(); return seq == 1 }) {
		t.Fatalf("cursor never advanced after the loader returned")
	}
	calls, _ := r.snapshot()
	if !slices.Equal(calls, []string{"end it-1"}) {
		t.Fatalf("calls = %q; want the End only, no legacy Completed", calls)
	}
	if _, completes := pf.snapshot(); len(completes) != 1 {
		t.Fatalf("completes = %q; want one background completion", completes)
	}
}

// Generation compare-and-retry: work prepared at generation 0 for seq 2 is
// discarded (never completed) when another application advances the
// generation to 1 first; seq 2 is fully reprepared at generation 1.
func TestIterationEventsGenerationCompareRepreparesStaleWork(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	r := &iterationRecorder{}
	pf := &prepareFake{}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	pf.hook = func(_ int, e modproto.Event, _ uint64) {
		if e.Data["iteration"] == "it-2" {
			once.Do(func() { close(entered) })
			<-release
		}
	}
	p, _ := readerWithPrepare(r, core, newMemCursor(), pf)
	p.PrepareEnd = func(ctx context.Context, e modproto.Event) (*modproto.AgentView, func() error, error) {
		generation := p.generation.Load()
		view := &modproto.AgentView{Name: e.Agent, GoalConfigRevision: generation}
		complete, err := pf.prepare(ctx, e, generation)
		return view, complete, err
	}
	loadReader(t, p)

	e1 := finished("dev-1", "it-1", "", "completed")
	e1.Seq = 1
	e2 := finished("dev-1", "it-2", "", "completed")
	e2.Seq = 2
	done := make(chan error, 1)
	go func() { done <- p.applyEvent(context.Background(), e2) }()
	<-entered
	if err := p.applyEvent(context.Background(), e1); err != nil {
		t.Fatalf("applyEvent(e1) = %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("applyEvent(e2) = %v", err)
	}
	calls, _ := pf.snapshot()
	var gens []uint64
	for _, c := range calls {
		if c.seq == 2 {
			gens = append(gens, c.gen)
		}
	}
	if !slices.Equal(gens, []uint64{0, 1}) {
		t.Fatalf("prepare generations for seq 2 = %v; want [0 1] (stale reprepared)", gens)
	}
	_, completes := pf.snapshot()
	if len(completes) != 2 || completes[0] == "" || strings.Contains(completes[0], "#1") {
		t.Fatalf("completes = %q; want the e1 completion and only the reprepared e2 completion", completes)
	}
	if again := completes[1]; !strings.HasSuffix(again, "#3") {
		t.Fatalf("second completion = %q; want the reprepared (third) prepare", again)
	}
	rec, ends := r.snapshot()
	if len(ends) != 2 || ends[1].Recipient == nil || ends[1].Recipient.GoalConfigRevision != 1 {
		t.Fatalf("reprepared recipient missing: %+v", ends)
	}
	if !slices.Equal(rec, []string{"end it-1", "end it-2"}) {
		t.Fatalf("ends = %q; want it-1 then it-2, each once", rec)
	}
}

// An event another application already applied is skipped by cursor, without
// a reprepare and without running its prepared completion.
func TestIterationEventsAlreadyAppliedIsSkippedByCursor(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	r := &iterationRecorder{}
	pf := &prepareFake{}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	pf.hook = func(n int, _ modproto.Event, _ uint64) {
		if n == 1 {
			once.Do(func() { close(entered) })
			<-release
		}
	}
	p, _ := readerWithPrepare(r, core, newMemCursor(), pf)
	loadReader(t, p)
	e1 := finished("dev-1", "it-1", "", "completed")
	e1.Seq = 1
	done := make(chan error, 1)
	go func() { done <- p.applyEvent(context.Background(), e1) }()
	<-entered
	if err := p.applyEvent(context.Background(), e1); err != nil {
		t.Fatalf("applyEvent (winner) = %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("applyEvent (already applied) = %v; want nil skip", err)
	}
	calls, completes := pf.snapshot()
	if len(calls) != 2 {
		t.Fatalf("prepares = %v; want exactly the two concurrent prepares, no reprepare", calls)
	}
	if len(completes) != 1 {
		t.Fatalf("completes = %q; want the winner only", completes)
	}
	if rec, _ := r.snapshot(); !slices.Equal(rec, []string{"end it-1"}) {
		t.Fatalf("ends = %q; want one", rec)
	}
}

// Sequence numbers with gaps from other event types do not cause a false
// retry: the generation counts applied events, never seq == cursor+1.
func TestIterationEventsSequenceGapsDoNotCauseFalseRetry(t *testing.T) {
	t.Parallel()
	e1 := finished("dev-1", "it-1", "", "completed")
	e1.Seq = 12
	e2 := changed("dev-1", modproto.ChangedStop)
	e2.Seq = 15
	core := &scriptedEvents{log: []modproto.Event{e1, e2}}
	cursor := newMemCursor()
	cursor.seq[iterationCursor] = 10
	r := &iterationRecorder{}
	pf := &prepareFake{}
	p, _ := readerWithPrepare(r, core, cursor, pf)
	drain(t, p)
	calls, completes := pf.snapshot()
	if len(calls) != 2 || calls[0].gen != 0 || calls[1].gen != 1 {
		t.Fatalf("prepares = %v; want generations [0 1] with no reprepare", calls)
	}
	if len(completes) != 2 {
		t.Fatalf("completes = %q; want both", completes)
	}
	if seq, saves := cursor.state(); seq != 15 || !slices.Equal(saves, []int64{12, 15}) {
		t.Fatalf("cursor = %d saves %v; want 15 after 12, 15", seq, saves)
	}
}

// Prepare and completion errors by event type: iteration.finished still runs
// End and advances; ordinary agent.changed logs and advances.
func TestIterationEventsPrepareAndCompletionErrorsAdvance(t *testing.T) {
	t.Parallel()
	boomPrepare := errors.New("prepare boom")
	boomComplete := errors.New("complete boom")
	cases := []struct {
		name        string
		event       modproto.Event
		prepareErr  map[string]error
		completeErr map[string]error
	}{
		{"finished prepare", finished("dev-1", "it-1", "", "completed"),
			map[string]error{modproto.EventIterationFinished: boomPrepare}, nil},
		{"finished completion", finished("dev-1", "it-1", "", "completed"),
			nil, map[string]error{modproto.EventIterationFinished: boomComplete}},
		{"changed prepare", changed("dev-1", modproto.ChangedConfig),
			map[string]error{modproto.EventAgentChanged: boomPrepare}, nil},
		{"changed completion", changed("dev-1", modproto.ChangedConfig),
			nil, map[string]error{modproto.EventAgentChanged: boomComplete}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			core := &scriptedEvents{}
			core.add(tc.event)
			cursor := newMemCursor()
			r := &iterationRecorder{}
			pf := &prepareFake{prepareErrs: tc.prepareErr, completeErrs: tc.completeErr}
			p, logs := readerWithPrepare(r, core, cursor, pf)
			drain(t, p)
			if seq, _ := cursor.state(); seq != 1 {
				t.Fatalf("cursor = %d; want 1 (advanced despite the error)", seq)
			}
			if tc.event.Type == modproto.EventIterationFinished {
				if calls, _ := r.snapshot(); !slices.Equal(calls, []string{"end it-1"}) {
					t.Fatalf("calls = %q; want the End to still run", calls)
				}
			}
			wantErr := boomPrepare
			if tc.completeErr != nil {
				wantErr = boomComplete
			}
			if !strings.Contains(logs.String(), wantErr.Error()) {
				t.Fatalf("log = %q; want the logged error %q", logs.String(), wantErr)
			}
		})
	}
}

// agent.config_changed holds cursor and generation on either error, returns
// the error, and applies on retry.
func TestIterationEventsGoalConfigHoldsCursorUntilRetry(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(configChanged("dev-1", false, 1))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	pf := &prepareFake{}
	p, _ := readerWithPrepare(r, core, cursor, pf)

	boom := errors.New("loader boom")
	pf.setErrs(map[string]error{modproto.EventAgentConfigChanged: boom}, nil)
	if err := p.Drain(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Drain with prepare error = %v; want it returned", err)
	}
	if seq, _ := cursor.state(); seq != 0 {
		t.Fatalf("cursor = %d; want 0 held", seq)
	}

	boomReset := errors.New("reset boom")
	pf.setErrs(nil, map[string]error{modproto.EventAgentConfigChanged: boomReset})
	if err := p.Drain(context.Background()); !errors.Is(err, boomReset) {
		t.Fatalf("Drain with completion error = %v; want it returned", err)
	}
	if seq, _ := cursor.state(); seq != 0 {
		t.Fatalf("cursor = %d; want 0 held after completion error", seq)
	}

	pf.setErrs(nil, nil)
	drain(t, p)
	if seq, _ := cursor.state(); seq != 1 {
		t.Fatalf("cursor = %d; want 1 after the successful retry", seq)
	}
	calls, completes := pf.snapshot()
	if len(calls) != 3 || calls[0].gen != 0 || calls[1].gen != 0 || calls[2].gen != 0 {
		t.Fatalf("prepares = %v; want generation 0 held across all retries", calls)
	}
	if len(completes) != 2 {
		t.Fatalf("completes = %q; want the failed completion and the successful retry", completes)
	}
}

// A malformed agent.config_changed event is fail-closed like any other
// config failure: the decode error is returned, cursor and generation do
// not advance, and no completion runs.
func TestIterationEventsMalformedGoalConfigHoldsCursor(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(modproto.Event{Type: modproto.EventAgentConfigChanged, Agent: "dev-1", Data: map[string]any{
		"field": "goal_enabled", "enabled": "not-a-bool", "goal_config_revision": float64(1)}})
	cursor := newMemCursor()
	r := &iterationRecorder{}
	pf := &prepareFake{}
	p, _ := readerWithPrepare(r, core, cursor, pf)
	for attempt := 0; attempt < 2; attempt++ {
		err := p.Drain(context.Background())
		if err == nil || !strings.Contains(err.Error(), modproto.EventAgentConfigChanged) {
			t.Fatalf("attempt %d: Drain = %v; want the decode error naming the config event", attempt, err)
		}
		if seq, _ := cursor.state(); seq != 0 {
			t.Fatalf("attempt %d: cursor = %d; want 0 held", attempt, seq)
		}
	}
	calls, completes := pf.snapshot()
	if len(completes) != 0 {
		t.Fatalf("completes = %q; want none for a malformed config event", completes)
	}
	for _, c := range calls {
		if c.gen != 0 {
			t.Fatalf("prepares = %v; want generation 0 held across retries", calls)
		}
	}
}

// Without Prepare, a legacy reader cannot apply agent.config_changed: it
// returns an error and holds cursor and generation instead of silently
// skipping the transition through Changed. Ordinary agent.changed keeps
// the legacy behaviour.
func TestIterationEventsGoalConfigWithoutPrepareHoldsCursor(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(configChanged("dev-1", false, 1))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor) // Prepare == nil, Changed records "changed"
	for attempt := 0; attempt < 2; attempt++ {
		err := p.Drain(context.Background())
		if err == nil || !strings.Contains(err.Error(), modproto.EventAgentConfigChanged) {
			t.Fatalf("attempt %d: Drain = %v; want an error naming the config event", attempt, err)
		}
		if seq, _ := cursor.state(); seq != 0 {
			t.Fatalf("attempt %d: cursor = %d; want 0 held", attempt, seq)
		}
	}
	if calls, _ := r.snapshot(); len(calls) != 0 {
		t.Fatalf("legacy calls = %q; want Changed never called for a config event", calls)
	}
}

// deletedAgentProjection answers 404 not_found for the deleted agent and its
// view for every other.
type deletedAgentProjection struct{}

func (deletedAgentProjection) Agent(_ context.Context, name string) (modproto.AgentView, error) {
	if name == "gone" {
		return modproto.AgentView{}, &modkit.CoreError{Status: 404, Code: "not_found", Msg: "agent gone does not exist"}
	}
	view := prepareAgentView()
	view.Name = name
	return view, nil
}

func (deletedAgentProjection) Agents(context.Context) ([]modproto.AgentView, error) { return nil, nil }

func (deletedAgentProjection) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, nil
}

func (deletedAgentProjection) TerminalAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	return nil, nil
}

// A deleted agent's agent.config_changed must not poison the iteration
// cursor: the preload's 404 is a logged no-op completion, the cursor and
// generation advance, and the next agent's config event applies normally
// (its disable clears its owned Goal).
func TestIterationEventsDeletedAgentConfigAdvancesCursor(t *testing.T) {
	t.Parallel()
	e := newPrepareEnv(t)
	for _, agent := range []string{"gone", prepareAgent} {
		e.exec(t, `INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at)
			VALUES (?, 'DEV-1', '2026-10-02T12:00:00.000000000Z')`, agent)
	}
	rec := NewReconciler(ReconcilerConfig{
		GoalStore: e.goals, Agents: deletedAgentProjection{},
		Clock: func() time.Time { return prepareAt }, Log: e.log,
	})
	core := &scriptedEvents{}
	core.add(configChanged("gone", false, 1), configChanged(prepareAgent, false, 2))
	cursor := newMemCursor()
	r := &iterationRecorder{}
	p, _ := r.reader(core, cursor)
	p.Prepare = func(ctx context.Context, ev modproto.Event, _ uint64) (func() error, error) {
		enabled, ok := ev.Data["enabled"].(bool)
		if !ok || ev.Type != modproto.EventAgentConfigChanged {
			return nil, fmt.Errorf("test Prepare: event %s has no enabled value", ev.Type)
		}
		return rec.PrepareGoalConfigChange(ctx, ev.Agent, enabled, ev.Seq)
	}
	drain(t, p)
	if seq, saves := cursor.state(); seq != 2 || !slices.Equal(saves, []int64{1, 2}) {
		t.Fatalf("cursor = %d, saves %v; want the deleted agent's event and its successor applied", seq, saves)
	}
	goalKey := func(agent string) string {
		t.Helper()
		var key string
		if err := e.st.DB.QueryRow(`SELECT current_task_key FROM task_agent_goals WHERE agent = ?`, agent).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return key
	}
	if key := goalKey("gone"); key != "DEV-1" {
		t.Fatalf("deleted agent's Goal row = %q; want untouched DEV-1 (nothing resets)", key)
	}
	if key := goalKey(prepareAgent); key != "" {
		t.Fatalf("live agent's Goal row = %q; want cleared by its disable event", key)
	}
}

type iterationPreload struct {
	tasks.Mailroom
	configProjection
	calls []string
}

func (p *iterationPreload) Agent(ctx context.Context, name string) (modproto.AgentView, error) {
	p.calls = append(p.calls, "agent")
	return p.configProjection.Agent(ctx, name)
}

func (p *iterationPreload) RecentAgentIterations(context.Context, string) ([]modproto.IterationView, error) {
	p.calls = append(p.calls, "recent")
	return nil, errors.New("preload failed")
}

func (p *iterationPreload) CloseMail(ctx context.Context, req modproto.MailCloseRequest) (int, error) {
	p.calls = append(p.calls, fmt.Sprintf("close %d", req.IfRecipient.SourceSeq))
	return 0, nil
}

func TestIterationEventsSkipObsoleteAndFailedGoalWork(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"agent", "history", "obsolete", "obsolete config"} {
		t.Run(phase, func(t *testing.T) {
			p := &iterationPreload{}
			view := modproto.AgentView{Name: "worker", EventAfter: 7}
			p.views = map[string]modproto.AgentView{"worker": view}
			e := finished("worker", "iter", "T-1", "completed")
			e.Seq = 8
			want := []string{"agent", "end", "close 8", "completed"}
			switch phase {
			case "agent":
				p.errs = map[string]error{"worker": errors.New("preload failed")}
			case "history":
				want = []string{"agent", "recent", "end", "close 8", "completed"}
			case "obsolete":
				e.Seq = 7
				want = []string{"agent", "end", "close 7", "completed"}
			case "obsolete config":
				e = configChanged("worker", false, 2)
				e.Seq = 6
				want = []string{"agent"}
			}
			logs := &syncBuffer{}
			r := &Runtime{
				service:  tasks.NewService(openGoalStore(t).DB, "customer", time.Now),
				goal:     NewReconciler(ReconcilerConfig{Agents: p}),
				dispatch: newWorkflowIngressSignal(),
			}
			r.service.SetMailroom(p)
			r.cfg.Log = slog.New(slog.NewTextHandler(logs, nil))
			r.cfg.Hooks.BeforeIterationCompleted = func(agent, id string) { p.calls = append(p.calls, "completed") }
			reader := r.newIterationEvents(nil)
			cursor := newMemCursor()
			reader.Cursor = cursor
			reader.End = func(ctx context.Context, end tasks.IterationEnd) error {
				p.calls = append(p.calls, "end")
				if end.SourceSeq != e.Seq || (end.Recipient == nil) != (phase == "agent") || end.Recipient != nil && *end.Recipient != view {
					t.Errorf("recipient: %+v, seq: %d", end.Recipient, end.SourceSeq)
				}
				return r.service.RecordIterationEnd(ctx, end)
			}
			if err := reader.applyEvent(t.Context(), e); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.calls, want) || len(r.dispatch.C()) != 1 {
				t.Errorf("calls %v, dispatch %d; want %v and one wake", p.calls, len(r.dispatch.C()), want)
			}
			if saved, _ := cursor.state(); saved != e.Seq {
				t.Errorf("saved %d, want %d", saved, e.Seq)
			}
			if strings.Contains(logs.String(), "preload failed") != (e.Seq == 8) {
				t.Errorf("logs: %s", logs.String())
			}
		})
	}
}
