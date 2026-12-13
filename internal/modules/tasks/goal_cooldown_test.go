package tasksmodule

import (
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/modkit"
)

func TestGoalDeliveryCooldownSources(t *testing.T) {
	t.Parallel()
	if strconv.IntSize < 64 {
		t.Skip("requires a 64-bit cooldown")
	}
	seconds := int64(10_000_000_000)
	start := time.Date(2026, 9, 1, 0, 0, 0, 123456789, time.UTC)
	due := time.Unix(start.Unix()+seconds, int64(start.Nanosecond())).UTC()
	for _, source := range []string{"owned", "projection", "newest letter"} {
		t.Run(source, func(t *testing.T) {
			f := newRedeliveryFixture(t)
			s := f.r.store
			view := testGoalView(t, s, "worker")
			view.GoalDeliveryCooldownS = int(seconds)
			view.LastGoalDeliveryAt = modkit.FormatTime(start.Add(-time.Hour))
			switch source {
			case "owned":
				if err := s.MarkGoalDelivered(t.Context(), view, start); err != nil {
					t.Fatal(err)
				}
			case "projection":
				view.LastGoalDeliveryAt = modkit.FormatTime(start)
			case "newest letter":
				execGoalSQL(t, s, `INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at) VALUES ('worker','T-1','')`)
				for _, sent := range []time.Time{start.Add(-time.Minute), start} {
					f.now = sent
					if _, err := f.mail.Send(mail.Letter{From: SenderGoal, To: "agent:worker", Kind: KindGoal, Body: "goal", NeedsReply: true}); err != nil {
						t.Fatal(err)
					}
				}
				execGoalSQL(t, s, `UPDATE mail SET dead_at=created_at, dead_reason='attempts' WHERE kind='task.goal'`)
			}

			// SQLite counts every write on the fixture's single writer, including a lazy seed.
			changes := func() int {
				t.Helper()
				var count int
				if err := f.base.DB.QueryRow("SELECT total_changes()").Scan(&count); err != nil {
					t.Fatal(err)
				}
				return count
			}
			before := changes()
			for _, now := range []time.Time{start.AddDate(0, 3, 0), due.Add(-1), due, due.Add(1)} {
				allowed, err := s.GoalDeliveryAllowed(t.Context(), f.core, view, now)
				if err != nil || allowed != !now.Before(due) {
					t.Errorf("at %v with deadline %v: allowed = %v, err = %v", now, due, allowed, err)
				}
				if changes() != before {
					t.Fatalf("eligibility check wrote to the database at %v", now)
				}
			}
		})
	}
}

func TestGoalDeliveryRejectsMalformedTime(t *testing.T) {
	t.Parallel()
	f := newRedeliveryFixture(t)
	s := f.r.store
	execGoalSQL(t, s, `INSERT INTO task_agent_goals(agent, current_task_key, last_delivery_at) VALUES ('worker','T-1','bad')`)
	allowed, err := s.GoalDeliveryAllowed(t.Context(), f.core, testGoalView(t, s, "worker"), f.now)
	if err == nil || allowed {
		t.Fatalf("malformed time: allowed = %v, err = %v", allowed, err)
	}
}

func TestCooldownWait(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 9, 1, 0, 0, 0, 123456789, time.UTC)
	check := func(seconds int, now time.Time, want time.Duration) {
		t.Helper()
		if got := cooldownWait(start, now, seconds); got != want {
			t.Errorf("cooldown %d s at %v: got %v, want %v", seconds, now, got, want)
		}
	}
	check(1, start.Add(-1), time.Second+1)
	check(math.MaxInt32, start, math.MaxInt32*time.Second)
	check(math.MaxInt32, start.Add(-1), math.MaxInt32*time.Second+1)
	check(60, start.Add(250*time.Millisecond), 59750*time.Millisecond)
	for _, seconds := range []int64{1, 60, 600, 601, 9_223_372_036, 9_223_372_037, 10_000_000_000} {
		if seconds > math.MaxInt {
			continue
		}
		due := time.Unix(start.Unix()+seconds, int64(start.Nanosecond())).UTC()
		check(int(seconds), due.Add(-time.Second), time.Second)
		check(int(seconds), due.Add(-1), 1)
		check(int(seconds), due, 0)
		check(int(seconds), due.Add(1), 0)
	}

	if strconv.IntSize == 64 {
		above := int64(9_223_372_037)
		check(int(above-1), start, 9_223_372_036*time.Second)
		check(int(above), start.Add(145_224_193), math.MaxInt64)
		check(int(above), start.Add(145_224_192), 24*time.Hour)
		check(math.MaxInt, start, 24*time.Hour)
		check(math.MaxInt, start.Add(-1), 24*time.Hour)
	}
}
