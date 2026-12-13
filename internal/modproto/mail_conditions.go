package modproto

import (
	"encoding/json"
	"errors"
	"strings"
)

const CodeGoalConflict = "goal_conflict"

// Tasks owns the sender and kind that the module API checks for Goal mail.
const (
	goalMailComponent = "goal"
	GoalMailSender    = "system:" + goalMailComponent
	GoalMailKind      = "task." + goalMailComponent
)

// GoalMailCondition identifies the snapshot used to decide a Goal send.
type GoalMailCondition struct {
	Incarnation        string `json:"incarnation"`
	GoalConfigRevision uint64 `json:"goal_config_revision"`
}

// RecipientCondition identifies the event that caused a mail close. Zero
// explicitly matches no lifetime, for legacy requests with no source event.
type RecipientCondition struct {
	SourceSeq int64 `json:"source_seq"`
}

var errMailCondition = errors.New("invalid mail condition")

func validConditionalRecipient(to string) bool {
	name, ok := strings.CutPrefix(to, "agent:")
	return ok && ValidAgentName(name)
}

// UnmarshalJSON preserves ordinary v1 decoding when no condition is present.
// A raw field distinguishes omission from null. For a conditional send,
// check exact keys before relying on Go's case-folded, merged values.
func (r *MailSendRequest) UnmarshalJSON(data []byte) error {
	type request MailSendRequest
	var wire struct {
		request
		Goal json.RawMessage `json:"if_goal"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Goal != nil {
		fields := ExactJSONFields(data, "if_goal", "from", "to", "subject", "text", "kind", "data", "notice", "instant", "idempotency_key")
		if fields == nil || !validConditionalRecipient(wire.To) || len(ExactJSONFields(wire.Goal, "incarnation", "goal_config_revision")) != 2 {
			return errMailCondition
		}
		var goal GoalMailCondition
		if json.Unmarshal(wire.Goal, &goal) != nil || !ValidAgentIncarnation(goal.Incarnation) {
			return errMailCondition
		}
		wire.IfGoal = &goal
	}
	*r = MailSendRequest(wire.request)
	return nil
}

// UnmarshalJSON validates the same condition for HTTP and durable outbox
// requests. A missing or malformed sequence must never become a valid zero.
func (r *MailCloseRequest) UnmarshalJSON(data []byte) error {
	type request MailCloseRequest
	var wire struct {
		request
		Recipient json.RawMessage `json:"if_recipient"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Recipient != nil {
		fields := ExactJSONFields(data, "if_recipient", "ids", "kinds", "to", "data", "author", "created_before", "note")
		seq := ExactJSONFields(wire.Recipient, "source_seq")["source_seq"]
		if fields == nil || !validConditionalRecipient(wire.To) || len(seq) == 0 || seq[0] == '-' {
			return errMailCondition
		}
		var recipient RecipientCondition
		if json.Unmarshal(seq, &recipient.SourceSeq) != nil {
			return errMailCondition
		}
		wire.IfRecipient = &recipient
	}
	*r = MailCloseRequest(wire.request)
	return nil
}
