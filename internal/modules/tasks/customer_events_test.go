package tasksmodule

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// customerCursorStore is the cursor store of the customer follower tests.
type customerCursorStore struct {
	mu        sync.Mutex
	seq       map[string]int64
	saves     []int64
	failSave  int64
	failTimes int
	failLoads int
	loadCalls int
}

func newCustomerCursorStore() *customerCursorStore {
	return &customerCursorStore{seq: map[string]int64{}}
}

func (m *customerCursorStore) EventCursor(name string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != "customer" {
		return 0, fmt.Errorf("cursor %q; want customer", name)
	}
	m.loadCalls++
	if m.failLoads > 0 {
		m.failLoads--
		return 0, errors.New("cursor load boom")
	}
	return m.seq[name], nil
}

func (m *customerCursorStore) loads() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadCalls
}

func (m *customerCursorStore) SaveEventCursor(name string, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name != "customer" {
		return fmt.Errorf("cursor %q; want customer", name)
	}
	if seq == m.failSave && m.failTimes > 0 {
		m.failTimes--
		return errors.New("disk full")
	}
	m.seq[name] = seq
	m.saves = append(m.saves, seq)
	return nil
}

func (m *customerCursorStore) state() (int64, []int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seq["customer"], slices.Clone(m.saves)
}

// customerRecorder records Apply and Resync calls and can fail or hold them.
type customerRecorder struct {
	mu        sync.Mutex
	applies   []string
	resyncs   int
	applyErr  func(call int) error
	resyncErr func(call int) error
	applyHold chan struct{}
	entered   chan struct{}
	enterOnce sync.Once
}

func (r *customerRecorder) apply(_ context.Context, previous, current string) error {
	r.mu.Lock()
	r.applies = append(r.applies, previous+"->"+current)
	n := len(r.applies)
	errFn, hold, entered := r.applyErr, r.applyHold, r.entered
	r.mu.Unlock()
	if entered != nil {
		r.enterOnce.Do(func() { close(entered) })
	}
	if hold != nil && n == 1 {
		<-hold
	}
	if errFn != nil {
		return errFn(n)
	}
	return nil
}

func (r *customerRecorder) resync(context.Context) error {
	r.mu.Lock()
	r.resyncs++
	n := r.resyncs
	errFn := r.resyncErr
	r.mu.Unlock()
	if errFn != nil {
		return errFn(n)
	}
	return nil
}

func (r *customerRecorder) snapshot() ([]string, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.applies), r.resyncs
}

func customerFollower(core modkit.Core, cursor EventCursor, r *customerRecorder) *CustomerEvents {
	return &CustomerEvents{
		Core: core, Cursor: cursor, Apply: r.apply, Resync: r.resync,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func renamed(previous, current string) modproto.Event {
	return modproto.Event{Type: modproto.EventCustomerRenamed, Data: map[string]any{
		"previous": previous, "current": current}}
}

func runCustomerFollower(p *CustomerEvents) (context.Context, context.CancelFunc, chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	return ctx, cancel, done
}

func adopted(t *testing.T, p *CustomerEvents) {
	t.Helper()
	select {
	case <-p.Adopted():
	case <-time.After(10 * time.Second):
		t.Fatal("the adoption barrier never opened")
	}
}

func barrierClosed(p *CustomerEvents) bool {
	select {
	case <-p.Adopted():
		return true
	default:
		return false
	}
}

// An empty log opens the barrier at once; a pending event is applied and
// its cursor saved before the first empty read opens it.
func TestCustomerEventsAdoptedAfterInitialDrain(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(renamed("user:olduser", "user:customer"))
	cursor := newCustomerCursorStore()
	r := &customerRecorder{}
	p := customerFollower(core, cursor, r)
	_, cancel, done := runCustomerFollower(p)
	defer cancel()
	adopted(t, p)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v; want nil after the context ended", err)
	}
	if applies, _ := r.snapshot(); !slices.Equal(applies, []string{"user:olduser->user:customer"}) {
		t.Fatalf("applies = %v; want the one rename", applies)
	}
	if seq, saves := cursor.state(); seq != 1 || !slices.Equal(saves, []int64{1}) {
		t.Fatalf("cursor = %d, saves %v; want 1 after the applied event", seq, saves)
	}
}

// An apply error holds the cursor and the barrier and is retried; the
// barrier opens only after a later attempt applies the event and an empty
// read follows.
func TestCustomerEventsApplyErrorHoldsCursorAndBarrier(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(renamed("user:olduser", "user:customer"))
	cursor := newCustomerCursorStore()
	r := &customerRecorder{
		applyErr: func(call int) error {
			if call == 1 {
				return errors.New("apply boom")
			}
			return nil
		},
		applyHold: make(chan struct{}),
		entered:   make(chan struct{}),
	}
	p := customerFollower(core, cursor, r)
	_, cancel, done := runCustomerFollower(p)
	defer cancel()
	<-r.entered
	if barrierClosed(p) {
		t.Fatal("the barrier opened while the first apply was held")
	}
	if seq, _ := cursor.state(); seq != 0 {
		t.Fatalf("cursor while held = %d; want 0 held", seq)
	}
	close(r.applyHold)
	adopted(t, p)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	applies, _ := r.snapshot()
	if len(applies) != 2 || applies[0] != "user:olduser->user:customer" || applies[1] != applies[0] {
		t.Fatalf("applies = %v; want the failed rename retried once", applies)
	}
	if seq, _ := cursor.state(); seq != 1 {
		t.Fatalf("cursor = %d; want 1 after the retry", seq)
	}
}

// When the save after a successful apply fails, the event is delivered
// again; the apply is idempotent, so the replay has no new effect and the
// cursor then advances.
func TestCustomerEventsReplayAfterFailedSave(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(renamed("user:olduser", "user:customer"))
	cursor := newCustomerCursorStore()
	cursor.failSave = 1
	cursor.failTimes = 1
	r := &customerRecorder{}
	p := customerFollower(core, cursor, r)
	_, cancel, done := runCustomerFollower(p)
	defer cancel()
	adopted(t, p)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	applies, _ := r.snapshot()
	if len(applies) != 2 {
		t.Fatalf("applies = %v; want the rename applied again after the failed save", applies)
	}
	if seq, saves := cursor.state(); seq != 1 || !slices.Equal(saves, []int64{1}) {
		t.Fatalf("cursor = %d, saves %v; want one saved cursor at 1", seq, saves)
	}
}

// An expired cursor runs one full resync before following from
// first_seq-1. A resync error holds the old cursor; a later apply error
// holds the cursor at first_seq-1; the barrier stays closed throughout.
func TestCustomerEventsExpiredCursorResyncsThenFollows(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(renamed("user:a", "user:customer"), renamed("user:b", "user:customer"),
		renamed("user:c", "user:customer"), renamed("user:olduser", "user:customer"))
	core.first = 4
	cursor := newCustomerCursorStore()
	r := &customerRecorder{
		resyncErr: func(call int) error {
			if call == 1 {
				return errors.New("resync boom")
			}
			return nil
		},
		applyErr: func(call int) error {
			if call == 1 {
				return errors.New("apply boom")
			}
			return nil
		},
		applyHold: make(chan struct{}),
		entered:   make(chan struct{}),
	}
	p := customerFollower(core, cursor, r)
	_, cancel, done := runCustomerFollower(p)
	defer cancel()
	<-r.entered
	if !testutil.WaitFor(10*time.Second, func() bool {
		seq, saves := cursor.state()
		return seq == 3 && len(saves) == 1
	}) {
		seq, saves := cursor.state()
		applies, resyncs := r.snapshot()
		t.Fatalf("cursor = %d saves %v applies %v resyncs %d; want cursor held at first_seq-1 after one resync",
			seq, saves, applies, resyncs)
	}
	if barrierClosed(p) {
		close(r.applyHold)
		t.Fatal("the barrier opened while the kept event's apply was held")
	}
	close(r.applyHold)
	adopted(t, p)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	applies, resyncs := r.snapshot()
	if resyncs != 2 {
		t.Fatalf("resyncs = %d; want the failed resync retried once, then one resync", resyncs)
	}
	// The kept event is applied twice: once failing, once succeeding; the
	// three expired events are never applied individually (the resync did
	// the full adoption).
	want := []string{"user:olduser->user:customer", "user:olduser->user:customer"}
	if !slices.Equal(applies, want) {
		t.Fatalf("applies = %v; want %v", applies, want)
	}
	if seq, saves := cursor.state(); seq != 4 || !slices.Equal(saves, []int64{3, 4}) {
		t.Fatalf("cursor = %d, saves %v; want first_seq-1 saved, then the kept event", seq, saves)
	}
}

// A no-op resync (nothing to discover) and an empty log open the barrier
// and change nothing.
func TestCustomerEventsNoOpResyncChangesNothing(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	cursor := newCustomerCursorStore()
	r := &customerRecorder{}
	p := customerFollower(core, cursor, r)
	_, cancel, done := runCustomerFollower(p)
	defer cancel()
	adopted(t, p)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	if applies, resyncs := r.snapshot(); len(applies) != 0 || resyncs != 0 {
		t.Fatalf("applies %v, resyncs %d; want none", applies, resyncs)
	}
	if seq, saves := cursor.state(); seq != 0 || len(saves) != 0 {
		t.Fatalf("cursor = %d, saves %v; want nothing saved", seq, saves)
	}
}

// A failed initial cursor load is retried with the customer backoff instead
// of ending Run: the follower never reaches its initial drain (so the
// adoption barrier never opens and no gated worker proceeds) unless the
// load eventually succeeds.
func TestCustomerEventsInitialCursorLoadFailureRetries(t *testing.T) {
	t.Parallel()
	core := &scriptedEvents{}
	core.add(renamed("user:olduser", "user:customer"))
	cursor := newCustomerCursorStore()
	cursor.failLoads = 1
	r := &customerRecorder{}
	p := customerFollower(core, cursor, r)
	_, cancel, done := runCustomerFollower(p)
	defer cancel()

	proceeded := make(chan struct{})
	go func() {
		<-p.Adopted()
		close(proceeded)
	}()

	if !testutil.WaitFor(10*time.Second, func() bool { return cursor.loads() >= 2 }) {
		select {
		case err := <-done:
			t.Fatalf("Run returned %v after %d cursor loads; want the initial load retried", err, cursor.loads())
		default:
			t.Fatalf("cursor loads = %d; want the failed initial load retried", cursor.loads())
		}
	}
	adopted(t, p)
	select {
	case <-proceeded:
	case <-time.After(10 * time.Second):
		t.Fatal("a worker gated on Adopted never proceeded after the barrier opened")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v", err)
	}
	if applies, _ := r.snapshot(); !slices.Equal(applies, []string{"user:olduser->user:customer"}) {
		t.Fatalf("applies = %v; want the pending rename applied after the retried load", applies)
	}
	if seq, _ := cursor.state(); seq != 1 {
		t.Fatalf("cursor = %d; want 1", seq)
	}
}
