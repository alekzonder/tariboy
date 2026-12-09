package loop

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/tasks"
)

func TestManagerReportsTheIterationEndBeforeTheGoalWake(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	finish := start.Add(5 * time.Minute)
	var calls []string
	var ends []tasks.IterationEnd
	m := NewManager(ManagerConfig{
		Clock: func() time.Time { return finish },
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		RecordIterationEnd: func(_ context.Context, end tasks.IterationEnd) error {
			calls = append(calls, "end")
			ends = append(ends, end)
			return errors.New("logged, not fatal")
		},
		IterationCompleted: func(string, string) { calls = append(calls, "completed") },
	})
	runner := m.runnerFor(agent.Agent{}).(*ShimRunner)
	runner.cfg.GoalRead("alice", "alice-1", "DEV-1", start)

	m.iterationCompleted("alice", "alice-1")
	want := tasks.IterationEnd{Agent: "alice", IterationID: "alice-1", GoalTaskKey: "DEV-1", StartedAt: start, FinishedAt: finish}
	if strings.Join(calls, ",") != "end,completed" || len(ends) != 1 || ends[0] != want {
		t.Fatalf("calls = %v ends = %#v; want the end %#v before the goal wake", calls, ends, want)
	}
	// The Goal is reported once: another completion of the same iteration, or
	// of an iteration the runner did not prepare, ran with no known Goal.
	m.iterationCompleted("alice", "alice-1")
	runner.cfg.GoalRead("alice", "alice-2", "DEV-1", start)
	m.iterationCompleted("alice", "alice-3")
	if len(ends) != 3 || ends[1].GoalTaskKey != "" || ends[2].GoalTaskKey != "" || ends[2].IterationID != "alice-3" {
		t.Fatalf("ends = %#v", ends)
	}
}

func TestManagerReportsAHarnessErrorAsAHarnessErrorEnd(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	var ends []tasks.IterationEnd
	completed := 0
	m := NewManager(ManagerConfig{
		Clock: func() time.Time { return start.Add(time.Minute) },
		RecordIterationEnd: func(_ context.Context, end tasks.IterationEnd) error {
			ends = append(ends, end)
			return nil
		},
		IterationCompleted: func(string, string) { completed++ },
	})
	st := &stubIterationStore{it: agent.Iteration{ID: "alice-1", Agent: "alice", Status: "harness_error"}}
	m.cfg.iterationStore = st
	m.noteIterationGoal("alice", "alice-1", "DEV-1", start)
	m.iterationCompleted("alice", "alice-1")
	// The end closes the Goal letter the harness never handled, so it does not
	// block the next Goal delivery; it is not an idle iteration.
	if len(ends) != 1 || !ends[0].HarnessError || ends[0].GoalTaskKey != "DEV-1" || completed != 1 {
		t.Fatalf("ends = %#v completed %d; want one harness-error end", ends, completed)
	}
	st.it = agent.Iteration{ID: "alice-2", Agent: "alice", Status: "done"}
	m.noteIterationGoal("alice", "alice-2", "DEV-1", start)
	m.iterationCompleted("alice", "alice-2")
	if len(ends) != 2 || ends[1].IterationID != "alice-2" || ends[1].HarnessError {
		t.Fatalf("ends = %#v", ends)
	}
}

func TestManagerReportsAGoalSelectedDuringTheIteration(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	var ends []tasks.IterationEnd
	m := NewManager(ManagerConfig{
		Clock: func() time.Time { return start.Add(time.Minute) },
		RecordIterationEnd: func(_ context.Context, end tasks.IterationEnd) error {
			ends = append(ends, end)
			return nil
		},
	})
	m.noteIterationGoal("alice", "alice-1", "", start)
	m.noteSelectedGoal("alice", "alice-1", "DEV-2")
	// A Goal already attached is not replaced.
	m.noteSelectedGoal("alice", "alice-1", "DEV-3")
	m.iterationCompleted("alice", "alice-1")
	if len(ends) != 1 || ends[0].GoalTaskKey != "DEV-2" || !ends[0].StartedAt.Equal(start) {
		t.Fatalf("ends = %#v", ends)
	}
}

// An iteration end whose close could not reach the core is logged at Debug;
// any other error, even beside an unreachable core, at Warn.
func TestManagerLogsAnUnreachableCoreAtIterationEndAtDebug(t *testing.T) {
	t.Parallel()
	unreachable := fmt.Errorf("close the notices of iteration alice-1: %w", unreachableErr{})
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"unreachable", errors.Join(unreachable), "level=DEBUG"},
		{"refused", errors.New("core answered 403"), "level=WARN"},
		{"unreachable and a real error", errors.Join(unreachable, errors.New("database is locked")), "level=WARN"},
	} {
		var buf bytes.Buffer
		m := NewManager(ManagerConfig{
			Clock: time.Now,
			Log:   slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
			RecordIterationEnd: func(context.Context, tasks.IterationEnd) error {
				return tc.err
			},
		})
		m.noteIterationGoal("alice", "alice-1", "DEV-1", time.Now())
		m.recordIterationEnd("alice", "alice-1")
		if !strings.Contains(buf.String(), "record iteration end") || !strings.Contains(buf.String(), tc.want) {
			t.Errorf("%s: log = %q; want %s", tc.name, buf.String(), tc.want)
		}
	}
}

// unreachableErr is an error of a core that is not listening, as the module
// SDK reports it.
type unreachableErr struct{}

func (unreachableErr) Error() string         { return "core unreachable" }
func (unreachableErr) CoreUnreachable() bool { return true }
