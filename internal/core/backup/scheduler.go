package backup

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

func calendarRow(row map[string]any) bool {
	return row["correlation_id"] == nil || row["correlation_id"] == ""
}

// Validate even obsolete rows before dropping them. An explicit module
// section supersedes all calendar state left in old core tables.
func splitCalendar(db *sql.DB, meta Meta, legacy map[string]map[string][]map[string]any) error {
	agent := meta.Tables["agents"][0]
	rule, exists := agent["schedule_rrule"]
	delete(agent, "schedule_rrule")
	data := map[string][]map[string]any{}
	if exists && rule != "" {
		if _, ok := rule.(string); !ok {
			return fmt.Errorf("restore: invalid schedule_rrule")
		}
		data["rules"] = []map[string]any{{"agent": agent["name"], "spec": rule}}
	}
	live, err := liveColumns(db, "schedules")
	if err != nil {
		return err
	}
	var deadlines []map[string]any
	for _, row := range meta.Tables["schedules"] {
		if row["agent"] != meta.Manifest.Agent {
			return fmt.Errorf("restore: invalid schedule owner")
		}
		_, recipient := row["recipient"]
		if channel, ok := row["channel"]; ok {
			if _, valid := channel.(string); !valid || recipient {
				return fmt.Errorf("restore: invalid schedules channel")
			}
			// A pre-0072 deadline targets the requester. The module
			// converts calendar channels itself using the original owner.
			if !calendarRow(row) {
				delete(row, "channel")
				row["recipient"] = "agent:" + meta.Manifest.Agent
			}
		}
		if !calendarRow(row) {
			if _, ok := row["correlation_id"].(string); !ok {
				return fmt.Errorf("restore: invalid schedule correlation_id")
			}
			deadlines = append(deadlines, row)
			continue
		}
		for c := range row {
			if !live[c] && c != "channel" {
				return fmt.Errorf("restore: archive column %q is not in table schedules", c)
			}
		}
		data["schedules"] = append(data["schedules"], row)
	}
	meta.Tables["schedules"] = deadlines
	if _, current := meta.Modules["scheduler"]; !current && len(data) > 0 {
		legacy["scheduler"] = data
	}
	return nil
}

// Only rewrite references in the generated notice. A subject can include
// arbitrary user text, including strings that happen to match a letter ID.
func remapDeadlineTemplate(row, original map[string]any, oldName, newName string) {
	id, _ := original["correlation_id"].(string)
	mapped, _ := row["correlation_id"].(string)
	raw, _ := row["message_template"].(string)
	var notice map[string]any
	if id == mapped || json.Unmarshal([]byte(raw), &notice) != nil || notice["kind"] != "deadline" {
		return
	}
	data, _ := notice["data"].(map[string]any)
	if data["request_id"] != id {
		return
	}
	data["request_id"] = mapped
	if text, ok := notice["text"].(string); ok {
		if suffix, ok := strings.CutPrefix(text, "Your request "+id+" to "); ok {
			suffix = strings.Replace(suffix, "agent:"+oldName+" has no reply", "agent:"+newName+" has no reply", 1)
			notice["text"] = "Your request " + mapped + " to " + suffix
		}
	}
	if updated, err := json.Marshal(notice); err == nil {
		row["message_template"] = string(updated)
	}
}
