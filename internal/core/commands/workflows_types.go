package commands

import "github.com/alekzonder/tariboy/internal/core/schedule"

// AgentSchedule is one of an agent's schedules in schedule.ls.
type AgentSchedule struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Spec       string `json:"spec"`
	To         string `json:"to"`
	NextFireAt string `json:"next_fire_at"`
	Enabled    bool   `json:"enabled"`
}

// AgentScheduleList is the schedule.ls result.
type AgentScheduleList struct {
	Schedules []AgentSchedule `json:"schedules"`
	Count     int             `json:"count"`
}

func agentScheduleFrom(s schedule.Schedule) AgentSchedule {
	return AgentSchedule{ID: s.ID, Kind: s.Kind, Spec: s.Spec, To: s.Recipient, NextFireAt: s.NextFireAt, Enabled: s.Enabled}
}
