package scheduler

import (
	"encoding/json"
	"fmt"
	"log/slog"

	api "github.com/alekzonder/tariboy/sdk/protocol"
)

// renderTemplate builds the letter of one firing from the schedule's message
// template {kind, subject, text, data, notice}. The older template field type
// names the kind when kind is absent, and an object subject is kept in data.
func renderTemplate(sch Schedule) api.ScheduledMailRequest {
	var tpl struct {
		Kind    string          `json:"kind"`
		Type    string          `json:"type"`
		Subject json.RawMessage `json:"subject"`
		Text    string          `json:"text"`
		Data    map[string]any  `json:"data"`
		Notice  bool            `json:"notice"`
	}
	if err := json.Unmarshal([]byte(sch.MessageTemplate), &tpl); err != nil {
		slog.Warn("schedule message template is not valid JSON; using defaults", "schedule", sch.ID)
	}
	kind := tpl.Kind
	if kind == "" {
		kind = tpl.Type
	}
	if kind == "" {
		kind = "schedule.fire"
	}
	if tpl.Data == nil {
		tpl.Data = map[string]any{}
	}

	subject := ""
	if len(tpl.Subject) > 0 && json.Unmarshal(tpl.Subject, &subject) != nil {
		var obj map[string]any
		if json.Unmarshal(tpl.Subject, &obj) == nil && obj != nil {
			tpl.Data["subject"] = obj
		}
	}
	if subject == "" {
		subject = fmt.Sprintf("Schedule %s", sch.ID)
	}
	return api.ScheduledMailRequest{Agent: sch.Agent, Incarnation: sch.Incarnation, ScheduleID: sch.ID, NextFireAt: sch.NextFireAt, To: sch.Recipient, Kind: kind, Subject: subject, Text: tpl.Text, Data: tpl.Data, Notice: tpl.Notice}
}
