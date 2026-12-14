package tasksmodule

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
)

// BenchmarkIterationEnd measures what the end of an iteration costs the
// module: the end recorded (tasks.Service.RecordIterationEnd), then the Goal
// reconcile of the agent (Reconciler.Reconcile). direct calls both
// as functions, as the loop did before the end became an event; event
// applies one pending iteration.finished through IterationEvents.Drain, which
// reads it from the real module API. Every core call of both cases (the close
// of the Goal letter, the read of the open Goal letters, the send of the
// next one) goes through the real module API. Each operation ends a new
// iteration of an agent whose Goal is a flexible task, two minutes after the
// one before, so the end closes the Goal letter the reconcile of the previous
// end sent and the reconcile sends a new one. The write of the event, which
// the core makes in the transaction of the iteration's terminal write, is
// outside the timer.
func BenchmarkIterationEnd(b *testing.B) {
	b.Run("direct", func(b *testing.B) {
		env := newIterationEndBench(b)
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			end := env.next(i)
			if err := env.e.svc.RecordIterationEnd(ctx, end); err != nil {
				b.Fatalf("record the end: %v", err)
			}
			if err := env.goals.Reconcile(ctx, end.Agent, end.IterationID); err != nil {
				b.Fatalf("reconcile: %v", err)
			}
		}
		b.StopTimer()
		env.checkSent(b, b.N)
	})
	b.Run("event", func(b *testing.B) {
		env := newIterationEndBench(b)
		ctx := context.Background()
		reader := &IterationEvents{Core: env.core, Cursor: env.e.svc, End: env.e.svc.RecordIterationEnd,
			Completed: func(agent, iteration string) {
				if err := env.goals.Reconcile(context.Background(), agent, iteration); err != nil {
					b.Errorf("reconcile: %v", err)
				}
			},
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		if err := reader.Drain(ctx); err != nil {
			b.Fatalf("drain: %v", err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			b.StopTimer()
			env.append(b, env.next(i))
			b.StartTimer()
			if err := reader.Drain(ctx); err != nil {
				b.Fatalf("drain: %v", err)
			}
		}
		b.StopTimer()
		env.checkSent(b, b.N)
	})
}

// iterationEndBench is an agent with a flexible Goal whose letters go
// through the real module API, and the reconciler of its Goal.
type iterationEndBench struct {
	e     *prepareEnv
	core  modkit.Core
	goals *Reconciler
	key   string
	// step is the number of ends so far; the reconciler's clock is two
	// minutes past the last one.
	step int
}

func newIterationEndBench(b *testing.B) *iterationEndBench {
	b.Helper()
	e := newPrepareEnv(b)
	core := moduleapitest.NewCore(b, e.st, e.mail, moduleapitest.TasksIdentity())
	e.svc.SetMailroom(core)
	env := &iterationEndBench{e: e, core: core}
	env.key = e.task(b, "FLEX-goal", tasks.CreateTaskInput{Title: "Write the report",
		Description: "Two pages on the release.", Assignee: prepareAgent}).Key
	env.goals = NewReconciler(ReconcilerConfig{GoalStore: e.goals, Agents: core, Mail: core,
		Clock: func() time.Time { return env.at(env.step) }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := env.goals.Reconcile(context.Background(), prepareAgent, ""); err != nil {
		b.Fatalf("first reconcile: %v", err)
	}
	if got := env.goalLetters(b, "open"); got != 1 {
		b.Fatalf("open Goal letters after the first reconcile = %d; want 1", got)
	}
	return env
}

// at is the moment of the end number step.
func (env *iterationEndBench) at(step int) time.Time {
	return prepareAt.Add(time.Duration(step) * 2 * time.Minute)
}

// next is the end of the iteration number i: one minute long, with the Goal
// as its focus.
func (env *iterationEndBench) next(i int) tasks.IterationEnd {
	env.step = i + 1
	finished := env.at(env.step)
	return tasks.IterationEnd{SourceSeq: int64(env.step), Recipient: &modproto.AgentView{Name: prepareAgent},
		Agent: prepareAgent, IterationID: fmt.Sprintf("it-%d", i), GoalTaskKey: env.key,
		StartedAt: finished.Add(-time.Minute), FinishedAt: finished}
}

// append writes iteration.finished for end as the core's terminal write does.
func (env *iterationEndBench) append(b *testing.B, end tasks.IterationEnd) {
	tx, err := env.e.st.DB.Begin()
	if err != nil {
		b.Fatal(err)
	}
	defer tx.Rollback()
	data := map[string]any{"iteration": end.IterationID, "focus_key": end.GoalTaskKey,
		"prepared_at": end.StartedAt.UTC().Format(time.RFC3339Nano),
		"finished_at": store.FormatTime(end.FinishedAt), "status": "done"}
	if err := modevents.AppendTx(tx, modproto.EventIterationFinished, end.Agent, data, end.FinishedAt); err != nil {
		b.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
}

// checkSent fails unless every one of n ends closed the open Goal letter and
// its reconcile sent the next one.
func (env *iterationEndBench) checkSent(b *testing.B, n int) {
	b.Helper()
	if open, all := env.goalLetters(b, "open"), env.goalLetters(b, ""); open != 1 || all != n+1 {
		b.Fatalf("Goal letters: %d open, %d in all; want 1 open of %d", open, all, n+1)
	}
}

// goalLetters counts the agent's Goal letters in state ("" for any).
func (env *iterationEndBench) goalLetters(b *testing.B, state string) int {
	b.Helper()
	q := `SELECT COUNT(*) FROM mail WHERE recipient = ? AND kind = ?`
	args := []any{"agent:" + prepareAgent, KindGoal}
	if state == "open" {
		q += ` AND answered_at = '' AND dead_at = ''`
	}
	var n int
	if err := env.e.st.DB.QueryRow(q, args...).Scan(&n); err != nil {
		b.Fatal(err)
	}
	return n
}
