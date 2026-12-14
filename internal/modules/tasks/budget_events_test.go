package tasksmodule

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// recordingBudget is the task service of the follower: it records the keys
// it was told of, answers each with the error fail gives, and keeps the
// cursor.
type recordingBudget struct {
	mu     sync.Mutex
	keys   []string
	fail   func(key string, call int) error
	cursor map[string]int64
}

func (r *recordingBudget) EventCursor(name string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cursor[name], nil
}

func (r *recordingBudget) SaveEventCursor(name string, seq int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cursor[name] = seq
	return nil
}

func (r *recordingBudget) HandleBudgetExhausted(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keys = append(r.keys, key)
	if r.fail == nil {
		return nil
	}
	return r.fail(key, len(r.keys))
}

func (r *recordingBudget) state() ([]string, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.keys), r.cursor["budget"]
}

// syncBuffer is a log buffer the follower's goroutine writes and the test
// reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// appendLimitEvents writes one ai.limit.exhausted event of each data.
func appendLimitEvents(t *testing.T, st *store.Store, datas ...map[string]any) {
	t.Helper()
	for _, data := range datas {
		tx, err := st.DB.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := modevents.AppendTx(tx, modproto.EventAILimitExhausted, "dev", data, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
}

// followUntil runs the follower against the real module API on st until the
// cursor reaches seq, and returns the keys handled and the log.
func followUntil(t *testing.T, st *store.Store, svc *recordingBudget, seq int64) ([]string, string) {
	t.Helper()
	core := moduleapitest.NewCore(t, st, mail.New(st, time.Now, nil), moduleapitest.TasksIdentity())
	logs := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- FollowBudgetEvents(ctx, core, svc, slog.New(slog.NewTextHandler(logs, nil))) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("FollowBudgetEvents = %v", err)
		}
	})
	if !testutil.WaitFor(10*time.Second, func() bool {
		_, cursor := svc.state()
		return cursor == seq
	}) {
		keys, cursor := svc.state()
		t.Fatalf("cursor = %d, keys %v; want %d", cursor, keys, seq)
	}
	keys, _ := svc.state()
	return keys, logs.String()
}

func limitData(module, value string) map[string]any {
	return map[string]any{"module": module, "limit": "task:1", "label": "task_id", "value": value,
		"limit_usd": 1, "spent_usd": 2}
}

// TestFollowBudgetEventsHandlesTheModulesEvents: the follower tells the task
// service of each ai.limit.exhausted event of a limit of tasks, skips the
// event of another module's limit, saves its cursor under the name budget,
// and reads an event again when the handler found the core unreachable.
func TestFollowBudgetEventsHandlesTheModulesEvents(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	appendLimitEvents(t, st, limitData("other", "TASK-other"), limitData("tasks", "TASK-a"))
	svc := &recordingBudget{cursor: map[string]int64{}, fail: func(_ string, call int) error {
		if call == 1 {
			return modkit.ErrCoreNotReady
		}
		return nil
	}}
	keys, _ := followUntil(t, st, svc, 2)
	if !slices.Equal(keys, []string{"TASK-a", "TASK-a"}) {
		t.Fatalf("handled %v; want TASK-a, unreachable once and read again", keys)
	}
}

// TestAFailingBudgetEventDoesNotStopLaterEvents: a handler that fails with
// an ordinary error is logged once and the cursor goes past the event, so
// the event of another value after it is handled.
func TestAFailingBudgetEventDoesNotStopLaterEvents(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	appendLimitEvents(t, st, limitData("tasks", "TASK-broken"), limitData("tasks", "TASK-ok"))
	svc := &recordingBudget{cursor: map[string]int64{}, fail: func(key string, _ int) error {
		if key == "TASK-broken" {
			return errors.New("workflow manifest missing")
		}
		return nil
	}}
	keys, logs := followUntil(t, st, svc, 2)
	if !slices.Equal(keys, []string{"TASK-broken", "TASK-ok"}) {
		t.Fatalf("handled %v; want each value once", keys)
	}
	if n := strings.Count(logs, "level=WARN"); n != 1 || !strings.Contains(logs, "seq=1") ||
		!strings.Contains(logs, "value=TASK-broken") || !strings.Contains(logs, "limit=task:1") {
		t.Fatalf("log = %q; want one warning naming seq 1, the value and the limit", logs)
	}
}
