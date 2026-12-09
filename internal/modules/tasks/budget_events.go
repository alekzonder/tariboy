package tasksmodule

import (
	"context"
	"encoding/json"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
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
// limit is skipped. The cursor is kept under the name budget. A handler
// error leaves the cursor, so the event is read again after the backoff of
// modkit.FollowEvents. An expired cursor goes on from the start of the kept
// log: an event lost that way is written again by the next refusal after the
// proxy's throttle. It returns only an error of reading the cursor.
func FollowBudgetEvents(ctx context.Context, core modkit.Core, svc BudgetEvents) error {
	load := func() (int64, error) { return svc.EventCursor(budgetCursor) }
	save := func(seq int64) error { return svc.SaveEventCursor(budgetCursor, seq) }
	handle := func(e modproto.Event) error {
		data, ok := limitExhausted(e)
		if !ok || data.Module != Name || data.Value == "" {
			return nil
		}
		return svc.HandleBudgetExhausted(ctx, data.Value)
	}
	onExpired := func() error { return nil }
	return modkit.FollowEvents(ctx, core, budgetEventTypes, load, handle, save, onExpired)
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
