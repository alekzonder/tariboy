package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/mailkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/modules/tasks/internal/store"
)

type fakeHost struct {
	moduleproto.Client
	snapshot      moduleproto.AgentSnapshot
	sent          map[string]mailkit.Letter
	loseReply     bool
	smallEnvelope bool
}

func (h *fakeHost) Call(_ context.Context, method string, input, result any) error {
	switch method {
	case "core.agent.snapshot":
		*result.(*moduleproto.AgentSnapshot) = h.snapshot
	case "core.mail.send":
		p := input.(mailkit.SendParams)
		if !p.Notice || p.Key == "" || p.IfInstance != h.snapshot.Instance {
			return errors.New("unsafe send")
		}
		if h.smallEnvelope && len(p.Text)+len(p.Subject) > 3800 {
			return &rpckit.Error{Code: -32602, Message: mailkit.ErrTooLarge.Error()}
		}
		letter, ok := h.sent[p.Key]
		if !ok {
			letter = mailkit.Letter{ID: int64(len(h.sent) + 1), Text: p.Text, Subject: p.Subject}
			h.sent[p.Key] = letter
		}
		if h.loseReply {
			h.loseReply = false
			return errors.New("connection lost")
		}
		*result.(*[]mailkit.Letter) = []mailkit.Letter{letter}
	case "core.mail.list":
		p := input.(mailkit.ListParams)
		for _, l := range h.sent {
			if p.Sent && l.ID == p.After+1 {
				*result.(*[]mailkit.Letter) = []mailkit.Letter{l}
			}
		}
	default:
		return errors.New("unexpected method")
	}
	return nil
}

func TestGoalDelivery(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := server{Store: db}
	defer s.DB.Close()
	a := store.Actor{Name: "bob", Instance: "abc"}
	host := &fakeHost{snapshot: moduleproto.AgentSnapshot{Name: a.Name, Instance: a.Instance, Running: true, Capabilities: []string{"mail", "tasks.goal", "tasks.show"}}, sent: map[string]mailkit.Letter{}, loseReply: true}
	s.Resolve = func(context.Context, string) (string, error) { return a.Instance, nil }
	apply := func(action string, in store.Input) {
		t.Helper()
		if _, err := s.Do(ctx, store.Actor{Operator: true}, action, in); err != nil {
			t.Fatal(err)
		}
	}
	apply("queue-create", store.Input{Queue: "DEV"})
	apply("create", store.Input{Queue: "DEV", Title: "work", Assignee: a.Name})
	run := func(action, key, iteration string) goalView {
		t.Helper()
		v, err := s.goal(ctx, host, host.snapshot, action, key, iteration)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := s.goal(ctx, host, host.snapshot, "sync", "", ""); err == nil {
		t.Fatal("missing send failure")
	}
	run("sync", "", "")
	if len(host.sent) != 1 {
		t.Fatal(host.sent)
	}
	host.snapshot.Active = true
	host.snapshot.LatestID = "1"
	if got := run("goal", "", "1"); got.Key != "DEV-1" {
		t.Fatal(got)
	}
	n := int64(-1)
	apply("create", store.Input{Queue: "DEV", Title: "urgent", Assignee: a.Name, Importance: &n})
	run("sync", "", "")
	if got := run("goal", "", "1"); got.Key != "DEV-1" || len(host.sent) != 1 {
		t.Fatal(got)
	}
	for k, l := range host.sent {
		l.Read = true
		host.sent[k] = l
	}
	host.snapshot.Active = false
	host.snapshot.LatestStatus = "completed"
	if got := run("sync", "", ""); got.Key != "DEV-2" || len(host.sent) != 2 {
		t.Fatal(got, host.sent)
	}
	run("sync", "", "")
	if got := run("pin", "DEV-1", ""); got.Key != "DEV-1" || len(host.sent) != 2 {
		t.Fatal(got)
	}
	host.snapshot.LatestID = "2"
	host.snapshot.LatestStatus = "failed"
	for k, l := range host.sent {
		l.Read = true
		host.sent[k] = l
	}
	run("sync", "", "")
	if got := run("sync", "", ""); got.Paused == "" || len(host.sent) != 2 {
		t.Fatal(got)
	}
	run("reset", "", "")
	run("sync", "", "")
	if len(host.sent) != 3 {
		t.Fatal(host.sent)
	}
}

func TestForbiddenCaller(t *testing.T) {
	for _, c := range []moduleproto.Caller{{Kind: "agent", Name: "bob"}, {Kind: "module", Name: "malicious"}, {}} {
		if _, err := actor(c); err == nil {
			t.Fatal(c)
		}
	}
	if _, err := decode("comment", json.RawMessage(`{"key":"DEV-1","text":"x","author":"customer"}`)); err == nil {
		t.Fatal("forged author")
	}
}

func TestWaitingReleasesPinBeforeResuming(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := server{Store: db}
	defer s.DB.Close()
	snap := moduleproto.AgentSnapshot{Name: "bob", Instance: "abc"}
	s.Resolve = func(context.Context, string) (string, error) { return snap.Instance, nil }
	apply := func(action string, in store.Input) {
		t.Helper()
		if _, err := s.Do(ctx, store.Actor{Operator: true}, action, in); err != nil {
			t.Fatal(err)
		}
	}
	apply("queue-create", store.Input{Queue: "DEV"})
	apply("create", store.Input{Queue: "DEV", Title: "work", Assignee: "bob"})
	apply("create", store.Input{Queue: "DEV", Title: "urgent", Assignee: "bob", Priority: "P1"})
	if _, err := s.goal(ctx, nil, snap, "pin", "DEV-1", ""); err != nil {
		t.Fatal(err)
	}
	apply("update", store.Input{Key: "DEV-1", Status: "waiting", Version: 1})
	apply("update", store.Input{Key: "DEV-1", Status: "open", Version: 2})
	got, err := s.goal(ctx, nil, snap, "goal", "", "")
	if err != nil || got.Pinned != "" || got.Key != "DEV-2" {
		t.Fatal(got, err)
	}
}

func TestGoalRecovery(t *testing.T) {
	for _, scenario := range []string{"offline", "retry", "pin during failure", "tied", "empty", "reassigned"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"))
			if err != nil {
				t.Fatal(err)
			}
			s := server{Store: db}
			defer s.DB.Close()
			host := &fakeHost{snapshot: moduleproto.AgentSnapshot{Name: "bob", Instance: "abc", Running: true, Capabilities: []string{"mail", "tasks.goal", "tasks.show"}}, sent: map[string]mailkit.Letter{}}
			s.Resolve = func(context.Context, string) (string, error) { return "abc", nil }
			apply := func(action string, in store.Input) {
				t.Helper()
				if _, err := s.Do(ctx, store.Actor{Operator: true}, action, in); err != nil {
					t.Fatal(err)
				}
			}
			run := func(action, key, iteration string) goalView {
				t.Helper()
				v, err := s.goal(ctx, host, host.snapshot, action, key, iteration)
				if err != nil {
					t.Fatal(err)
				}
				return v
			}
			apply("queue-create", store.Input{Queue: "DEV"})
			if scenario == "empty" {
				host.snapshot.Active, host.snapshot.LatestID = true, "1"
				run("goal", "", "1")
			}
			apply("create", store.Input{Queue: "DEV", Title: "work", Assignee: "bob"})
			if scenario == "empty" {
				if got := run("goal", "", "1"); got.Key != "" {
					t.Fatal(got)
				}
				return
			}
			run("sync", "", "")
			host.snapshot.Active, host.snapshot.LatestID = true, "1"
			run("goal", "", "1")
			apply("create", store.Input{Queue: "DEV", Title: "urgent", Assignee: "bob", Priority: "P1"})
			for k, l := range host.sent {
				l.Read = true
				host.sent[k] = l
			}
			switch scenario {
			case "reassigned":
				apply("assign", store.Input{Key: "DEV-1", Version: 1})
				apply("assign", store.Input{Key: "DEV-1", Version: 2, Agent: "bob"})
				if got := run("goal", "", "1"); got.Key != "" {
					t.Fatal(got)
				}
			case "offline":
				host.snapshot.LatestID = "2"
				if got := run("goal", "", "2"); got.Key != "DEV-2" {
					t.Fatal(got)
				}
			case "pin during failure":
				run("pin", "DEV-2", "")
				host.snapshot.Active, host.snapshot.LatestStatus = false, "failed"
				if got := run("sync", "", ""); got.Paused == "" || len(host.sent) != 1 {
					t.Fatal(got, host.sent)
				}
			case "tied":
				host.snapshot.Active, host.snapshot.LatestStatus = false, "completed"
				run("sync", "", "")
				apply("update", store.Input{Key: "DEV-2", Version: 1, Priority: "P2"})
				if got := run("sync", "", ""); got.Key != "DEV-2" {
					t.Fatal(got)
				}
			case "retry":
				host.snapshot.Active, host.snapshot.LatestStatus = false, "completed"
				host.loseReply = true
				if _, err := s.goal(ctx, host, host.snapshot, "sync", "", ""); err == nil {
					t.Fatal("expected failure")
				}
				host.sent = map[string]mailkit.Letter{} // The host did not accept the second send.
				apply("assign", store.Input{Key: "DEV-2", Version: 1})
				run("sync", "", "")
				for _, l := range host.sent {
					if l.Subject != "Goal DEV-1" {
						t.Fatal(l)
					}
				}
			}
		})
	}
}

func TestEventCommitDoesNotWaitForMail(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	s := server{Store: db}
	host := &fakeHost{snapshot: moduleproto.AgentSnapshot{Name: "bob", Instance: "abc", Running: true, Capabilities: []string{"mail", "tasks.goal", "tasks.show"}}, sent: map[string]mailkit.Letter{}, loseReply: true}
	db.Resolve = func(context.Context, string) (string, error) { return "abc", nil }
	if _, err := s.Do(ctx, store.Actor{Operator: true}, "queue-create", store.Input{Queue: "DEV"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(ctx, store.Actor{Operator: true}, "create", store.Input{Queue: "DEV", Title: "work", Assignee: "bob"}); err != nil {
		t.Fatal(err)
	}
	if err := s.reconcile(ctx, host, "observe"); err != nil || len(host.sent) > 0 {
		t.Fatal(err, host.sent)
	}
	revision := s.revision
	if revision == "" {
		t.Fatal("missing goal invalidation")
	}
	if err := s.reconcile(ctx, host, "changed"); err == nil {
		t.Fatal("expected unavailable mail")
	}
	host.loseReply = true
	for _, action := range []string{"observe", "changed"} {
		if err := s.reconcile(ctx, host, action); err != nil || !host.loseReply {
			t.Fatal("premature retry", err)
		}
	}
	if s.revision != revision {
		t.Fatal("delivery state invalidated goal")
	}
	host.loseReply = false
	if err := s.reconcile(ctx, host, "sync"); err != nil || len(host.sent) != 1 {
		t.Fatal(err, host.sent)
	}
}

func TestNoticeFitsMailResult(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.DB.Close()
	s := server{Store: db}
	host := &fakeHost{snapshot: moduleproto.AgentSnapshot{Instance: "abc"}, sent: map[string]mailkit.Letter{}, smallEnvelope: true}
	db.Resolve = func(context.Context, string) (string, error) { return "abc", nil }
	for action, input := range []store.Input{{Queue: "DEV"}, {Queue: "DEV", Title: "work"}, {Key: "DEV-1", Text: "@bob " + strings.Repeat("ж", 2000)}} {
		if _, err := s.Do(ctx, store.Actor{Operator: true}, []string{"queue-create", "create", "comment"}[action], input); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := s.Pending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range pending {
		if d.Kind == "mention" {
			if err := s.deliver(ctx, host, d); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(host.sent[d.ID].Text, "DEV-1 comment #1") {
				t.Fatal("missing reference")
			}
			return
		}
	}
	t.Fatal("missing mention")
}

func TestNoticeRetriesOnlyForSmallerKnownLimit(t *testing.T) {
	d := store.Delivery{ID: "mention_123", Kind: "mention", Name: "bob", Instance: "abc", Subject: "DEV-1", Text: "DEV-1 comment #1 " + strings.Repeat("x", 120)}
	for _, tc := range []struct {
		data  string
		retry bool
	}{
		{`[]`, false},
		{`{}`, false},
		{`{"max_message_size":32}`, false},
		{`{"max_message_size":500}`, false},
		{`{"max_message_size":80}`, true},
	} {
		rejection := &rpckit.Error{Code: -32602, Message: "message limit", Data: json.RawMessage(tc.data)}
		host := &noticeHost{err: rejection}
		err := sendNotice(t.Context(), mailkit.Client{RPC: host}, d)
		if !tc.retry {
			if err != rejection || len(host.calls) != 1 {
				t.Fatalf("unexpected retry for %s: %v, %v", tc.data, host.calls, err)
			}
			continue
		}
		if err != nil || len(host.calls) != 2 {
			t.Fatal(host.calls, err)
		}
		retry := host.calls[1]
		if retry.Key != d.ID || retry.IfInstance != d.Instance || len(retry.Subject)+len(retry.Text) > 80 || !strings.HasPrefix(retry.Text, "DEV-1 comment #1") {
			t.Fatal(retry)
		}
	}
}

type noticeHost struct {
	moduleproto.Client
	calls []mailkit.SendParams
	err   error
}

func (h *noticeHost) Call(_ context.Context, _ string, input, _ any) error {
	h.calls = append(h.calls, input.(mailkit.SendParams))
	if len(h.calls) == 1 {
		return h.err
	}
	return nil
}
