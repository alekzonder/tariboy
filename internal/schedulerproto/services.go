// Package schedulerproto defines the core-only services of Scheduler.
package schedulerproto

import (
	"context"
	"strings"

	"github.com/alekzonder/tariboy/sdk/protocol"
)

type Services struct {
	Call func(context.Context, string, string, any, any) error
}

func call[T any](ctx context.Context, s Services, name string, in any) (T, error) {
	var out T
	if s.Call == nil {
		return out, protocol.ModuleUnavailable("scheduler")
	}
	err := s.Call(ctx, "scheduler", name, in, &out)
	return out, err
}

type Owner struct {
	Agent       string `json:"agent"`
	Incarnation string `json:"incarnation"`
}

type Schedule struct {
	ID              string `json:"id"`
	Agent           string `json:"agent"`
	Incarnation     string `json:"incarnation"`
	Kind            string `json:"kind"`
	Spec            string `json:"spec"`
	Recipient       string `json:"recipient"`
	Channel         string `json:"channel,omitempty"`
	MessageTemplate string `json:"message_template"`
	NextFireAt      string `json:"next_fire_at"`
	Enabled         bool   `json:"enabled"`
	CreatedAt       string `json:"created_at"`
}

type ListResult struct {
	Schedules []Schedule `json:"schedules"`
}

type Target struct {
	Owner Owner  `json:"owner"`
	ID    string `json:"id"`
}

type CancelResult struct {
	Canceled bool `json:"canceled"`
}

type Change struct {
	Owner Owner  `json:"owner"`
	Text  string `json:"text"`
}

type Summary struct {
	Agent          string `json:"agent"`
	Incarnation    string `json:"incarnation"`
	Schedule       string `json:"schedule"`
	ScheduleNextAt string `json:"schedule_next_at"`
}

type Batch struct {
	Owners []Owner `json:"owners"`
}

type BatchResult struct {
	Summaries []Summary `json:"summaries"`
}

type Pending struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Spec string `json:"spec"`
	At   string `json:"at"`
}

type PendingResult struct {
	Items []Pending `json:"items"`
}

type Decision struct {
	Owner  Owner  `json:"owner"`
	ID     string `json:"id"`
	Action string `json:"action"`
}

type Resolution struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	State  string `json:"state"`
}

const (
	ListService      = "calendar.list"
	AddService       = "calendar.add"
	CancelService    = "calendar.cancel"
	RuleService      = "rule.get"
	SetRuleService   = "rule.set"
	SummariesService = "rule.summaries"
	PendingService   = "calendar.pending"
	ResolveService   = "calendar.resolve"
)

func (s Services) List(ctx context.Context, o Owner) ([]Schedule, error) {
	v, err := call[ListResult](ctx, s, ListService, o)
	return v.Schedules, err
}

func (s Services) Add(ctx context.Context, v Schedule) (Schedule, error) {
	return call[Schedule](ctx, s, AddService, v)
}

func (s Services) Cancel(ctx context.Context, o Owner, id string) error {
	_, err := call[CancelResult](ctx, s, CancelService, Target{o, id})
	return err
}

func (s Services) Rule(ctx context.Context, o Owner) (Summary, error) {
	return call[Summary](ctx, s, RuleService, o)
}

func (s Services) SetRule(ctx context.Context, o Owner, text string) (Summary, error) {
	return call[Summary](ctx, s, SetRuleService, Change{o, text})
}

func (s Services) Summaries(ctx context.Context, owners []Owner) ([]Summary, error) {
	v, err := call[BatchResult](ctx, s, SummariesService, Batch{owners})
	return v.Summaries, err
}

func (s Services) Pending(ctx context.Context, o Owner) ([]Pending, error) {
	v, err := call[PendingResult](ctx, s, PendingService, o)
	return v.Items, err
}

func (s Services) Resolve(ctx context.Context, o Owner, id, action string) (Resolution, error) {
	return call[Resolution](ctx, s, ResolveService, Decision{o, id, action})
}

// RecipientForChannel maps the channel of an older schedule call to the
// recipient the 0072 migration gives it: the service chat and the inbox of an
// agent become that agent, anything else the agent that owns the schedule.
func RecipientForChannel(agent, channel string) string {
	if name, ok := strings.CutPrefix(channel, "chat:service:"); ok && name != "" && !strings.Contains(name, ":") {
		return "agent:" + name
	}
	if rest, ok := strings.CutPrefix(channel, "agent:"); ok {
		if name, ok := strings.CutSuffix(rest, ":inbox"); ok && name != "" && !strings.Contains(name, ":") {
			return "agent:" + name
		}
	}
	return "agent:" + agent
}
