package tasksmodule

import (
	"context"
	"fmt"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// redeliveryPauseMax bounds the growing pause before a Goal is sent again
// after failed iterations. It never shortens the configured cooldown.
const redeliveryPauseMax = 10 * time.Minute

// failureStreakWindow is how many recent iterations FailureStreak reads: the
// pause reaches its bound long before.
const failureStreakWindow = 64

// EventGoalRedelivered is the audit event written for each Goal sent again
// after a failed iteration.
const EventGoalRedelivered = "goal_redelivered"

// Recorder is the slice of the agent's audit log the reconciler writes to.
type Recorder interface {
	Record(typ, source, iterationID string, data map[string]any) int64
}

// Stopper stops an armed timer.
type Stopper interface {
	Stop() bool
}

// FailureStreak is an agent's run of failed iterations, newest first.
type FailureStreak struct {
	// Count is the iterations in a row that ended without loop.sh done
	// (harness_error, timeout, no_i_am_done) since the last done one; killed
	// and failed iterations are skipped.
	Count      int
	LastID     string
	LastStatus string
	LastEnded  time.Time
	Running    bool // the newest iteration still runs
	Halted     bool // a stop policy halted the loop (PolicyHalted only)
	Cooldown   time.Duration
}

// Failed reports whether the newest iteration is a finished failure.
func (f FailureStreak) Failed() bool { return isFailure(f.LastStatus) }

// Due is when the Goal is sent again after the newest failed iteration.
func (f FailureStreak) Due() time.Time {
	return f.LastEnded.Add(redeliveryPause(f.Cooldown, f.Count))
}

// Wire iteration statuses (modproto.IterationView.Status).
const (
	statusRunning = "running"
	statusDone    = "done"
)

func isFailure(status string) bool {
	switch status {
	case "harness_error", "timeout", "no_i_am_done":
		return true
	}
	return false
}

// failureStreak computes an agent's failed iterations in a row from the
// recent-64 rowid-DESC projection and the agent view. Only PolicyHalted
// (an error-reason halt) suppresses redelivery; an idle-only halt does not.
func failureStreak(view modproto.AgentView, recent []modproto.IterationView) (FailureStreak, error) {
	streak := FailureStreak{
		Cooldown: time.Duration(view.GoalDeliveryCooldownS) * time.Second,
		Halted:   view.PolicyHalted,
	}
	if len(recent) > failureStreakWindow {
		recent = recent[:failureStreakWindow]
	}
	for i, it := range recent {
		st := it.Status
		if i == 0 {
			streak.LastID, streak.LastStatus = it.ID, st
			streak.Running = st == statusRunning
			// Only a failed newest iteration needs its end time: the pause
			// runs from it.
			if isFailure(st) && it.EndedAt != "" {
				endedAt, err := modkit.ParseStoredTime(it.EndedAt)
				if err != nil {
					return FailureStreak{}, fmt.Errorf("iteration %s ended_at: %w", it.ID, err)
				}
				streak.LastEnded = endedAt
			}
		}
		if st == statusDone {
			break
		}
		if isFailure(st) {
			streak.Count++
		}
	}
	return streak, nil
}

// redeliveryPause is the wait after the n-th failed iteration in a row:
// max(cooldown, min(cooldown × 2^(n−1), redeliveryPauseMax)).
func redeliveryPause(cooldown time.Duration, n int) time.Duration {
	pause := cooldown
	for i := 1; i < n && pause < redeliveryPauseMax; i++ {
		pause *= 2
	}
	return max(cooldown, min(pause, redeliveryPauseMax))
}

// redeliver decides the Goal wake after a failed newest iteration and
// reports whether it handled the agent. It sends the Goal again with reason
// retry once the growing pause has passed, at most once per failed
// iteration, and writes a goal_redelivered event; before that it arms the
// timer. A halted loop gets nothing until Start clears the halt.
func (r *Reconciler) redeliver(ctx context.Context, work goalWork, goal Goal) (bool, error) {
	view := work.view
	streak, err := failureStreak(view, work.recent)
	if err != nil {
		return true, fmt.Errorf("read failed iterations of %s: %w", view.Name, err)
	}
	if !streak.Failed() {
		return false, nil
	}
	if streak.Halted {
		return true, nil
	}
	now := r.clock().UTC()
	if due := streak.Due(); now.Before(due) {
		r.armRedelivery(due)
		return true, nil
	}
	goal.Reason = "retry"
	letter := goalLetter(goal, streak.LastID)
	sent, err := r.letterSent(ctx, letter.To, letter.IdempotencyKey)
	if err != nil || sent {
		return true, err
	}
	allowed, err := r.store.GoalDeliveryAllowed(ctx, r.mail, view, now)
	if err != nil {
		return true, fmt.Errorf("check task goal delivery for %s: %w", view.Name, err)
	}
	if !allowed {
		return true, nil
	}
	if err := r.send(ctx, letter); err != nil {
		return true, fmt.Errorf("send task goal for %s: %w", view.Name, err)
	}
	if err := r.store.MarkGoalDelivered(ctx, view, now); err != nil {
		return true, fmt.Errorf("record task goal delivery for %s: %w", view.Name, err)
	}
	if r.audit != nil {
		if rec := r.audit(view.Name); rec != nil {
			rec.Record(EventGoalRedelivered, "system", streak.LastID, map[string]any{
				"task_key": goal.TaskKey, "failures": streak.Count,
				"pause_s": int(redeliveryPause(streak.Cooldown, streak.Count) / time.Second), "last_status": string(streak.LastStatus),
			})
		}
	}
	return true, nil
}

// letterSent reports whether recipient already holds a Goal letter with key,
// open, closed or dead, asking the core.
func (r *Reconciler) letterSent(ctx context.Context, recipient, key string) (bool, error) {
	ctx, cancel := tasks.MailContext(ctx)
	defer cancel()
	letters, err := r.mail.Letters(ctx, modproto.MailLettersQuery{
		To: recipient, Kinds: []string{KindGoal}, State: "any", IdempotencyKey: key, Limit: 1,
	})
	if err != nil {
		return false, fmt.Errorf("read the goal letters of %s: %w", recipient, err)
	}
	return len(letters) > 0, nil
}

// armRedelivery arms the one redelivery timer for due unless it is already
// armed for an earlier or equal time. The timer wakes a full pass.
func (r *Reconciler) armRedelivery(due time.Time) {
	r.timerMu.Lock()
	defer r.timerMu.Unlock()
	if r.timer != nil && !due.Before(r.timerDue) {
		return
	}
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timerGen++
	gen := r.timerGen
	r.timerDue = due
	r.timer = r.afterFunc(due.Sub(r.clock()), func() {
		r.timerMu.Lock()
		if r.timerGen == gen {
			r.timer = nil
		}
		r.timerMu.Unlock()
		r.Signal()
	})
}

func (r *Reconciler) stopRedeliveryTimer() {
	r.timerMu.Lock()
	defer r.timerMu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.timerGen++
}
