package scheduler

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

var alice = p.Owner{Agent: "alice", Incarnation: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}

type host struct {
	modkit.Core
	periods  []api.DisabledPeriod
	mails    []api.ScheduledMailRequest
	attempts []api.AutomaticIterationRequest
	lost     bool
	state    string
	owner    p.Owner
}

func (h *host) Agent(_ context.Context, name string) (api.AgentView, error) {
	return api.AgentView{Name: h.owner.Agent, Incarnation: h.owner.Incarnation}, nil
}

func (h *host) DisabledPeriods(_ context.Context, after int64) ([]api.DisabledPeriod, error) {
	if after == 0 {
		return h.periods, nil
	}
	return nil, nil
}

func (h *host) SendScheduledMail(_ context.Context, r api.ScheduledMailRequest) error {
	h.mails = append(h.mails, r)
	if h.lost {
		return modkit.ErrScheduledMailUnknown
	}
	return nil
}

func (h *host) AutomaticIteration(_ context.Context, r api.AutomaticIterationRequest) (api.AutomaticIterationResult, error) {
	h.attempts = append(h.attempts, r)
	if h.lost {
		return api.AutomaticIterationResult{}, modkit.ErrAutomaticIterationUnknown
	}
	return api.AutomaticIterationResult{State: h.state}, nil
}

func setup(t *testing.T) (*process, *host, *time.Time) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s, err := Open(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	h := &host{state: "armed", owner: alice}
	return &process{Store: s, core: h}, h, &now
}

func add(t *testing.T, s *process, kind, spec string) Schedule {
	v, err := s.Add(Schedule{Agent: alice.Agent, Incarnation: alice.Incarnation, Kind: kind, Spec: spec, Recipient: "agent:alice", MessageTemplate: `{"type":"old","subject":{"name":"x"},"notice":true}`})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCrashAndCancel(t *testing.T) {
	s, h, now := setup(t)
	a := add(t, s, "cron", "* * * * *")
	b := add(t, s, "oneshot", "2026-01-01T00:01:00Z")
	*now = now.Add(8 * time.Minute)
	check(t, s.Cancel(b.Agent, b.Incarnation, b.ID))
	h.lost = true
	if err := s.fire(t.Context(), a); !errors.Is(err, modkit.ErrScheduledMailUnknown) {
		t.Fatal(err)
	}
	if err := s.Cancel(a.Agent, a.Incarnation, a.ID); !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
	h.lost = false
	check(t, s.tick(t.Context()))
	check(t, s.tick(t.Context()))
	rows, err := s.List(a.Agent, a.Incarnation)
	check(t, err)
	if len(h.mails) != 2 || !reflect.DeepEqual(h.mails[0], h.mails[1]) || h.mails[0].Kind != "old" || !h.mails[0].Notice || h.mails[0].Data["subject"] == nil || len(rows) != 1 || rows[0].NextFireAt != modkit.FormatTime(now.Add(time.Minute)) {
		t.Fatal(rows, h.mails)
	}
}

func TestDisable(t *testing.T) {
	for _, action := range []string{"run", "cancel"} {
		t.Run(action, func(t *testing.T) {
			s, h, now := setup(t)
			add(t, s, "cron", "* * * * *")
			add(t, s, "oneshot", "2026-01-01T00:01:00Z")
			_, err := s.SetRule(alice.Agent, alice.Incarnation, "DTSTART:20260101T000100Z RRULE:FREQ=DAILY;COUNT=1")
			check(t, err)
			h.periods = []api.DisabledPeriod{{ID: 3, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(3*time.Minute + time.Second))}}
			*now = now.Add(3*time.Minute + time.Second)
			check(t, s.reconcile(t.Context()))
			check(t, s.reconcile(t.Context()))
			check(t, s.tick(t.Context()))
			pending, err := s.pending(alice)
			check(t, err)
			if len(pending) != 2 || len(h.mails)+len(h.attempts) != 0 {
				t.Fatal(pending, h)
			}
			for _, item := range pending {
				for range 2 {
					_, err := s.resolve(t.Context(), alice, item.ID, action)
					check(t, err)
				}
			}
			if action == "run" {
				if len(h.mails) != 1 || len(h.attempts) != 1 {
					t.Fatal(h)
				}
				h.state = "started"
				*now = now.Add(5 * time.Second)
				check(t, s.tick(t.Context()))
				if h.attempts[1].Occurrence != h.attempts[0].Occurrence || h.attempts[1].Action != "status" {
					t.Fatal(h)
				}
			} else if len(h.mails)+len(h.attempts) != 0 {
				t.Fatal(h)
			}
			pending, err = s.pending(alice)
			check(t, err)
			if len(pending) != 0 {
				t.Fatal(pending)
			}
		})
	}
}

func TestRuleRecovery(t *testing.T) {
	s, h, now := setup(t)
	_, err := s.SetRule(alice.Agent, alice.Incarnation, "DTSTART;TZID=America/New_York:20260307T090000 RRULE:FREQ=DAILY")
	check(t, err)
	*now = time.Date(2026, 3, 7, 13, 0, 0, 0, time.UTC)
	check(t, s.tick(t.Context()))
	*now = now.Add(4 * time.Hour)
	h.state = "missed"
	check(t, s.tick(t.Context()))
	if len(h.attempts) != 3 || h.attempts[0].At != "2026-03-07T14:00:00.000000000Z" || h.attempts[2].At != "2026-03-08T13:00:00.000000000Z" {
		t.Fatal(h.attempts)
	}
}

func TestDisableStartIsInclusive(t *testing.T) {
	s, h, now := setup(t)
	_, err := s.SetRule(alice.Agent, alice.Incarnation, "DTSTART:20260101T000100Z RRULE:FREQ=DAILY;COUNT=1")
	check(t, err)
	*now = now.Add(time.Minute + time.Millisecond)
	h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(time.Minute))}}
	check(t, s.reconcile(t.Context()))
	items, err := s.pending(alice)
	check(t, err)
	if len(items) != 0 {
		t.Fatal("held occurrence before disable", items)
	}
}

func TestAutomaticUnknown(t *testing.T) {
	s, h, now := setup(t)
	_, err := s.SetRule(alice.Agent, alice.Incarnation, "DTSTART:20260101T000100Z RRULE:FREQ=DAILY;COUNT=1")
	check(t, err)
	h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(time.Hour))}}
	*now = now.Add(time.Hour)
	ctx := t.Context()
	check(t, s.reconcile(ctx))
	items, err := s.pending(alice)
	check(t, err)
	h.lost = true
	if _, err := s.resolve(ctx, alice, items[0].ID, "run"); !errors.Is(err, modkit.ErrAutomaticIterationUnknown) {
		t.Fatal(err)
	}
	h.lost = false
	h.state = "started"
	s = &process{Store: s.Store, core: h}
	check(t, s.tick(ctx))
	if len(h.attempts) != 2 || h.attempts[1].Occurrence != h.attempts[0].Occurrence || h.attempts[1].Action != "status" {
		t.Fatal(h.attempts)
	}
	for _, action := range []string{"cancel", "run"} {
		v, err := s.resolve(ctx, alice, items[0].ID, action)
		check(t, err)
		if v.State != "done" || len(h.attempts) != 2 {
			t.Fatal(v, h.attempts)
		}
	}
}

func TestTimeZoneChange(t *testing.T) {
	s, h, now := setup(t)
	s.location = time.FixedZone("first", 3600)
	_, err := s.SetRule(alice.Agent, alice.Incarnation, "DTSTART:20260101T090000 RRULE:FREQ=DAILY")
	check(t, err)
	check(t, s.tick(t.Context()))
	s.location = time.FixedZone("second", 7200)
	s = &process{Store: s.Store, core: h}
	h.state = "missed"
	check(t, s.tick(t.Context()))
	if len(h.attempts) != 3 || h.attempts[2].At != modkit.FormatTime(now.Add(7*time.Hour)) {
		t.Fatal(h.attempts)
	}
}

func TestReservedDuringDisable(t *testing.T) {
	s, h, now := setup(t)
	a := add(t, s, "oneshot", "2026-01-01T00:01:00Z")
	h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(time.Hour))}}
	*now = now.Add(time.Minute)
	h.lost = true
	if err := s.fire(t.Context(), a); !errors.Is(err, modkit.ErrScheduledMailUnknown) {
		t.Fatal(err)
	}
	*now = now.Add(time.Hour)
	h.lost = false
	check(t, s.reconcile(t.Context()))
	check(t, s.tick(t.Context()))
	items, err := s.pending(alice)
	check(t, err)
	if len(items) != 1 || len(h.mails) != 1 {
		t.Fatal(items, h.mails)
	}
}

func TestManualMissedThenCancel(t *testing.T) {
	s, h, now := setup(t)
	_, err := s.SetRule(alice.Agent, alice.Incarnation, "DTSTART:20260101T000100Z RRULE:FREQ=DAILY;COUNT=1")
	check(t, err)
	h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(time.Hour))}}
	*now = now.Add(time.Hour)
	ctx := t.Context()
	check(t, s.reconcile(ctx))
	items, err := s.pending(alice)
	check(t, err)
	id := items[0].ID
	_, err = s.resolve(ctx, alice, id, "run")
	check(t, err)
	*now = now.Add(5 * time.Second)
	h.state = "missed"
	check(t, s.tick(ctx))
	check(t, s.tick(ctx))
	items, err = s.pending(alice)
	check(t, err)
	if len(items) != 1 || len(h.attempts) != 2 {
		t.Fatal(items, h.attempts)
	}
	h.state = "armed"
	_, err = s.resolve(ctx, alice, id, "run")
	check(t, err)
	h.state = "missed"
	_, err = s.resolve(ctx, alice, id, "cancel")
	check(t, err)
	if len(h.attempts) != 4 || h.attempts[3].Action != "cancel" || h.attempts[2].Occurrence == h.attempts[0].Occurrence || h.attempts[2].Occurrence != h.attempts[3].Occurrence {
		t.Fatal(h.attempts)
	}
}

func TestCronRecoveryUsesLocalTime(t *testing.T) {
	s, h, now := setup(t)
	s.location = time.FixedZone("MSK", 3*3600)
	*now = now.In(s.location)
	first := add(t, s, "cron", "0 9 * * *")
	if first.NextFireAt != "2026-01-01T09:00:00.000000000Z" {
		t.Fatal(first)
	}
	h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(10 * time.Hour))}}
	check(t, s.reconcile(t.Context()))
	*now = now.Add(30 * time.Hour)
	check(t, s.tick(t.Context()))
	if len(h.mails) != 1 || h.mails[0].NextFireAt != "2026-01-02T06:00:00.000000000Z" {
		t.Fatal(h.mails)
	}
	rows, err := s.List(alice.Agent, alice.Incarnation)
	check(t, err)
	if len(rows) != 1 || rows[0].NextFireAt != "2026-01-03T06:00:00.000000000Z" {
		t.Fatal(rows)
	}
}

func TestCronRecoveryAfterEnable(t *testing.T) {
	for _, delay := range []time.Duration{0, 8 * time.Minute} {
		t.Run(delay.String(), func(t *testing.T) {
			s, h, now := setup(t)
			add(t, s, "cron", "* * * * *")
			end := now.Add(2 * time.Minute)
			h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(end)}}
			*now = end.Add(delay)
			check(t, s.reconcile(t.Context()))
			check(t, s.tick(t.Context()))
			check(t, s.tick(t.Context()))
			if len(h.mails) != 1 || h.mails[0].NextFireAt != modkit.FormatTime(end) {
				t.Fatal(h.mails)
			}
			rows, err := s.List(alice.Agent, alice.Incarnation)
			check(t, err)
			if rows[0].NextFireAt != modkit.FormatTime(now.Add(time.Minute)) {
				t.Fatal(rows)
			}
		})
	}
}

const singleton = "DTSTART:20260101T090000 RRULE:FREQ=DAILY;COUNT=1"

func TestSingletonReceiptAfterZoneChange(t *testing.T) {
	for _, disable := range []bool{false, true} {
		s, h, now := setup(t)
		s.location = time.FixedZone("first", 0)
		_, err := s.SetRule(alice.Agent, alice.Incarnation, singleton)
		check(t, err)
		ctx := t.Context()
		check(t, s.tick(ctx))
		*now = now.Add(9*time.Hour + 30*time.Minute)
		h.lost = true
		rules, err := s.rules()
		check(t, err)
		if err := s.automatic(ctx, rules[0], s.gate(alice.Agent)); !errors.Is(err, modkit.ErrAutomaticIterationUnknown) {
			t.Fatal(err)
		}
		h.lost = false
		h.state = "started"
		s.location = time.FixedZone("second", -3600)
		if disable {
			h.periods = []api.DisabledPeriod{{ID: 1, DisabledAt: modkit.FormatTime(*now), EnabledAt: modkit.FormatTime(now.Add(time.Hour))}}
			*now = now.Add(time.Hour)
		}
		s = &process{Store: s.Store, core: h}
		check(t, s.reconcile(ctx))
		check(t, s.tick(ctx))
		pending, err := s.pending(alice)
		check(t, err)
		summary, err := s.summary(alice)
		check(t, err)
		if len(h.attempts) != 3 || h.attempts[2].Action != "status" || h.attempts[2].Occurrence != h.attempts[0].Occurrence || len(pending) > 0 || summary.ScheduleNextAt != "" {
			t.Errorf("disable %v: %v %v %v", disable, h.attempts, pending, summary)
		}
	}
}
