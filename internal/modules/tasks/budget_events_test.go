package tasksmodule

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modevents"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// recordingBudget is the task service of the follower: it records the keys
// it was told of, fails the first fail calls, and keeps the cursor.
type recordingBudget struct {
	mu     sync.Mutex
	keys   []string
	fail   int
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
	if r.fail > 0 {
		r.fail--
		return errors.New("database is locked")
	}
	return nil
}

func (r *recordingBudget) state() ([]string, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.keys), r.cursor["budget"]
}

// TestFollowBudgetEventsHandlesTheModulesEvents: the follower tells the task
// service of each ai.limit.exhausted event of a limit of tasks, skips the
// event of another module's limit, saves its cursor under the name budget,
// and reads an event again after the handler failed.
func TestFollowBudgetEventsHandlesTheModulesEvents(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	core := moduleapitest.NewCore(t, st, mail.New(st, time.Now, nil), moduleapitest.TasksIdentity())
	for _, data := range []map[string]any{
		{"module": "other", "limit": "x", "label": "task_id", "value": "TASK-other", "limit_usd": 1, "spent_usd": 1},
		{"module": "tasks", "limit": "task:1", "label": "task_id", "value": "TASK-a", "limit_usd": 1, "spent_usd": 2},
	} {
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
	svc := &recordingBudget{fail: 1, cursor: map[string]int64{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- FollowBudgetEvents(ctx, core, svc) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("FollowBudgetEvents = %v", err)
		}
	})
	if !testutil.WaitFor(10*time.Second, func() bool {
		_, cursor := svc.state()
		return cursor == 2
	}) {
		keys, cursor := svc.state()
		t.Fatalf("cursor = %d, keys %v; want 2", cursor, keys)
	}
	if keys, _ := svc.state(); !slices.Equal(keys, []string{"TASK-a", "TASK-a"}) {
		t.Fatalf("handled %v; want TASK-a, failed once and read again", keys)
	}
}
