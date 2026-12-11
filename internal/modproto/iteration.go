package modproto

import "time"

// Time limits of the iteration hooks.
const (
	// IterationPrepareTimeout is how long the core waits for
	// iteration.prepare; past it the preparation of the iteration fails.
	IterationPrepareTimeout = 30 * time.Second
	// MailTidyTimeout is how long the core waits for mail.tidy; past it the
	// core logs the error and counts the letters as they are.
	MailTidyTimeout = 10 * time.Second
)

// Prompt slots an iteration.prepare answer fills.
const (
	SlotMode = "mode" // the text after the mode name in the mode line
	SlotGoal = "goal" // the text of the Goal section
)

// ModeRequest is the mode of an iteration without a focus.
const ModeRequest = "request"

// IterationPrepareRequest is the body of iteration.prepare.
type IterationPrepareRequest struct {
	// Agent is the agent whose iteration is prepared.
	Agent string `json:"agent"`
	// Iteration is the id of the iteration; empty in a dry run.
	Iteration string `json:"iteration,omitempty"`
	// At is the moment of preparation.
	At time.Time `json:"at"`
	// DryRun marks a call of the prompt preview: no iteration and no
	// letters, and the module changes nothing.
	DryRun bool `json:"dry_run,omitempty"`
	// AgentConfig is one core snapshot of the agent, loaded before the
	// preparation. A dry run makes no core call of its own, so the preview
	// supplies the same snapshot a real preparation carries.
	AgentConfig AgentView `json:"agent_config"`
	// Letters are the agent's open letters in render order. LettersKnown is
	// false when the core could not read them and in a dry run.
	Letters      []IterationLetter `json:"letters,omitempty"`
	LettersKnown bool              `json:"letters_known"`
}

// IterationLetter is one open letter of the agent in IterationPrepareRequest.
type IterationLetter struct {
	ID   string `json:"id"`
	Kind string `json:"kind,omitempty"`
	From string `json:"from"`
	// FocusKey is the key the core compares with the focus when it selects
	// the letters of an iteration (today: the letter's data.task_key, as
	// SQLite's json_extract gives it as text); empty for a letter about
	// none.
	FocusKey string         `json:"focus_key,omitempty"`
	Data     map[string]any `json:"data,omitempty"`
}

// IterationFocus is what an iteration works on: a key only the module
// interprets, and the mode of the iteration.
type IterationFocus struct {
	Key  string `json:"key"`
	Mode string `json:"mode"`
}

// IterationLabels are the labels of the iteration's AI lease.
type IterationLabels struct {
	TaskID string `json:"task_id,omitempty"`
	EpicID string `json:"epic_id,omitempty"`
}

// IterationPrepareResponse is the answer of iteration.prepare.
type IterationPrepareResponse struct {
	Focus IterationFocus `json:"focus"`
	// LettersByFocus: render only the letters whose data.task_key equals
	// Focus.Key ("" selects the letters about no task). False: render all.
	LettersByFocus bool            `json:"letters_by_focus"`
	Labels         IterationLabels `json:"labels"`
	// Slots are the prompt texts by slot name (SlotMode, SlotGoal).
	Slots map[string]string `json:"slots,omitempty"`
}

// IterationFinished is the data of an iteration.finished event; the event's
// agent field names the agent.
type IterationFinished struct {
	Iteration string `json:"iteration"`
	// FocusKey is "" when the iteration had no focus or the core lost it in
	// a restart.
	FocusKey string `json:"focus_key"`
	// PreparedAt is the moment sent as At to iteration.prepare, RFC 3339 with
	// nanoseconds in UTC; empty when the iteration was not prepared.
	PreparedAt string `json:"prepared_at,omitempty"`
	// FinishedAt is the row's ended_at, in the stored time format.
	FinishedAt string `json:"finished_at"`
	// Status is the row's terminal status.
	Status string `json:"status"`
}

// IterationFocusRequest sets, or with Clear takes back, the focus of an
// agent's running iteration. Without Clear it sets the lease labels when the
// lease has none and the focus key when the iteration has none.
type IterationFocusRequest struct {
	Agent     string `json:"agent"`
	Iteration string `json:"iteration"`
	// Key is the focus key to set; empty sets none.
	Key string `json:"key,omitempty"`
	// Labels are the lease labels to set; a set needs Labels.TaskID.
	Labels IterationLabels `json:"labels,omitempty"`
	// Clear, when present, takes back the parts it names instead of a set;
	// Key and Labels are then ignored.
	Clear *IterationFocusParts `json:"clear,omitempty"`
}

// IterationFocusParts names the two parts of an iteration's focus: its focus
// key and the labels of its AI lease.
type IterationFocusParts struct {
	Key    bool `json:"key"`
	Labels bool `json:"labels"`
}

// IterationFocusResponse is the answer of POST iterations/focus.
type IterationFocusResponse struct {
	// Leases is the number of live leases of the iteration the call matched;
	// 0 when the iteration is not the agent's running one, has no live
	// lease, or (on a set) its lease carries other labels. A clear answers 0.
	Leases int `json:"leases"`
	// Set is what this call set, or with Clear what it cleared.
	Set IterationFocusParts `json:"set"`
}

// AgentChanged is the data of an agent.changed event.
type AgentChanged struct {
	// Reason is one of ChangedStart, ChangedStop, ChangedConfig,
	// ChangedRestart and ChangedImage.
	Reason string `json:"reason"`
}

// AgentConfigChanged is the data of an agent.config_changed event: one
// goal_enabled transition, with the configuration revision it produced. It
// never carries a task key.
type AgentConfigChanged struct {
	// Field is the setting that changed ("goal_enabled").
	Field string `json:"field"`
	// Enabled is the new goal_enabled value.
	Enabled bool `json:"enabled"`
	// GoalConfigRevision is the revision after the transition.
	GoalConfigRevision uint64 `json:"goal_config_revision"`
}

// CustomerRenamed is the data of a customer.renamed event: a full
// user:<login> principal renamed to another, written when the first-run
// customer login adoption rewrites the customer's mail in the core.
type CustomerRenamed struct {
	Previous string `json:"previous"`
	Current  string `json:"current"`
}

// MailTidyRequest is the body of mail.tidy.
type MailTidyRequest struct {
	Agent string `json:"agent"`
}

// MailTidyResponse is the answer of mail.tidy.
type MailTidyResponse struct {
	// Closed is how many letters the module closed.
	Closed int `json:"closed"`
}
