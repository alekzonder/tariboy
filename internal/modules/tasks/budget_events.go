package tasksmodule

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
)

// budgetCursor is the name of the budget follower's cursor in the event log.
const budgetCursor = "budget"

// budgetEventTypes are the event types the budget follower reads.
var budgetEventTypes = []string{modproto.EventAILimitExhausted}

// BudgetEvents is the part of the task service the budget follower uses:
// tasks.Service.
type BudgetEvents interface {
	EventCursor(name string) (int64, error)
	SaveEventCursor(name string, seq int64) error
	HandleBudgetExhausted(ctx context.Context, key string) error
}

// FollowBudgetEvents reads the ai.limit.exhausted events of the core until
// ctx ends: for a limit of this module it pauses or blocks the task of the
// refused request (HandleBudgetExhausted); the event of another module's
// limit is skipped. The cursor is kept under the name budget.
//
// The event is read again, after the backoff of modkit.FollowEvents, only
// when the handler did not get to try: ctx ended, or the core could not be
// reached (tasks.MailUnreachable). Any other handler error is logged once
// and the cursor goes past the event, so one task whose reaction fails for
// good does not stop the reactions of the later ones; the next refusal of
// its value after the proxy's throttle window writes a new event.
//
// An expired cursor goes on from the start of the kept log: an event lost
// that way is written again by the next refusal after the throttle. Such a
// replay may also block again a task the customer unblocked by hand while
// it is still over its limit, as the next refusal would.
//
// It returns only an error of reading the cursor.
func FollowBudgetEvents(ctx context.Context, core modkit.Core, svc BudgetEvents, log *slog.Logger) error {
	load := func() (int64, error) { return svc.EventCursor(budgetCursor) }
	save := func(seq int64) error { return svc.SaveEventCursor(budgetCursor, seq) }
	onExpired := func() error { return nil }
	return modkit.FollowEvents(ctx, core, budgetEventTypes, load, budgetReaction(ctx, svc, log), save, onExpired)
}

func budgetReaction(ctx context.Context, svc BudgetEvents, log *slog.Logger) func(modproto.Event) error {
	return func(e modproto.Event) error {
		data, ok := limitExhausted(e)
		if !ok || data.Module != Name || data.Value == "" {
			return nil
		}
		err := svc.HandleBudgetExhausted(ctx, data.Value)
		if err == nil || ctx.Err() != nil || tasks.MailUnreachable(err) {
			return err
		}
		log.Warn("task budget exhausted: pause or block failed; the next refusal retries",
			"seq", e.Seq, "value", data.Value, "limit", data.Limit, "err", err)
		return nil
	}
}

// drainBudgetEvents applies the same reactions as FollowBudgetEvents up to
// an explicit empty page. As in modkit.FollowEvents an expired cursor probes
// zero before using the retained boundary. Failures leave supervision to retry.
func drainBudgetEvents(ctx context.Context, core modkit.Core, svc BudgetEvents, log *slog.Logger) error {
	after, err := svc.EventCursor(budgetCursor)
	if err != nil {
		return err
	}
	handle := budgetReaction(ctx, svc, log)
	for ctx.Err() == nil {
		page, err := core.Events(ctx, after, budgetEventTypes, 0)
		if modkit.IsCursorExpired(err) {
			after = 0
			page, err = core.Events(ctx, 0, budgetEventTypes, 0)
			var ce *modkit.CoreError
			if modkit.IsCursorExpired(err) && errors.As(err, &ce) && ce.FirstSeq > 0 {
				after = ce.FirstSeq - 1
				if err := svc.SaveEventCursor(budgetCursor, after); err != nil {
					return err
				}
				continue
			}
			if err == nil {
				err = svc.SaveEventCursor(budgetCursor, 0)
			}
		}
		if err != nil {
			return err
		}
		if page == nil {
			return errors.New("missing Tasks budget events")
		}
		if len(page) == 0 {
			return nil
		}
		for _, e := range page {
			if err := handle(e); err != nil {
				return err
			}
			if err := svc.SaveEventCursor(budgetCursor, e.Seq); err != nil {
				return err
			}
			after = e.Seq
		}
	}
	return ctx.Err()
}

// limitExhausted decodes the data of an ai.limit.exhausted event; false for
// another type or data of another shape.
func limitExhausted(e modproto.Event) (modproto.AILimitExhausted, bool) {
	var data modproto.AILimitExhausted
	if e.Type != modproto.EventAILimitExhausted {
		return data, false
	}
	raw, err := json.Marshal(e.Data)
	if err != nil {
		return data, false
	}
	return data, json.Unmarshal(raw, &data) == nil
}
