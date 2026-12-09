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
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tasks"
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
		{Agent: "dev-1", IterationID: "it-1", GoalTaskKey: "DEV-1", StartedAt: started, FinishedAt: ended, HarnessError: true},
		{Agent: "dev-2", IterationID: "it-2", StartedAt: started, FinishedAt: ended},
		{Agent: "dev-1", IterationID: "it-3", GoalTaskKey: "DEV-1", StartedAt: started, FinishedAt: ended},
	}
	for i, end := range ends {
		w := wantEnds[i]
		if end.Agent != w.Agent || end.IterationID != w.IterationID || end.GoalTaskKey != w.GoalTaskKey ||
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
