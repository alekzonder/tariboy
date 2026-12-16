package protocol

import "errors"

const PermSchedulerCallbacks = "scheduler.callbacks"

// ScheduledMailRequest identifies one firing. The core owns sender and key.
type ScheduledMailRequest struct {
	Agent       string         `json:"agent"`
	Incarnation string         `json:"incarnation"`
	ScheduleID  string         `json:"schedule_id"`
	NextFireAt  string         `json:"next_fire_at"`
	To          string         `json:"to"`
	Kind        string         `json:"kind"`
	Subject     string         `json:"subject"`
	Text        string         `json:"text"`
	Data        map[string]any `json:"data,omitempty"`
	Notice      bool           `json:"notice"`
}

type ScheduledMailResult struct {
	Completed bool `json:"completed"`
}

func (r *ScheduledMailResult) UnmarshalJSON(data []byte) error {
	type result ScheduledMailResult
	if decodeProjectionFields(data, (*result)(r), "completed") != nil || !r.Completed {
		return errors.New("invalid scheduled mail acknowledgement")
	}
	return nil
}

type DisabledPeriodsRequest struct {
	After int64 `json:"after"`
}

type DisabledPeriod struct {
	ID         int64  `json:"id"`
	DisabledAt string `json:"disabled_at"`
	EnabledAt  string `json:"enabled_at"`
}

type DisabledPeriodsResult struct {
	Periods []DisabledPeriod `json:"periods"`
}
