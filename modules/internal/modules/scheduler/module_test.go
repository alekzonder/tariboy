package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	p "github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/sdk/modkit"
	api "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestPrivate(t *testing.T) {
	s, h, _ := setup(t)
	m := New("1.0.0")
	if len(m.Services) != 8 {
		t.Fatal(len(m.Services))
	}
	for _, v := range m.Services {
		if v.Public || v.ModuleCallable {
			t.Fatal(v.Name)
		}
	}
	c := p.Services{Call: func(ctx context.Context, module, name string, in, out any) error {
		if module != "scheduler" {
			t.Fatal(module)
		}
		for _, svc := range m.Services {
			if svc.Name == name {
				b, err := json.Marshal(in)
				check(t, err)
				result, err := svc.Handler(ctx, b)
				if err != nil {
					return err
				}
				b, err = json.Marshal(result)
				check(t, err)
				return json.Unmarshal(b, out)
			}
		}
		return errors.New(name)
	}}
	ctx := t.Context()
	var e modkit.Error
	if _, err := c.List(ctx, alice); !errors.As(err, &e) || e.Status != 503 {
		t.Fatal(err)
	}
	m.current = s
	_, err := c.SetRule(ctx, alice, "FREQ=DAILY")
	check(t, err)
	summaries, err := c.Summaries(ctx, []p.Owner{alice})
	check(t, err)
	if len(summaries) != 1 || summaries[0].Schedule == "" || summaries[0].ScheduleNextAt == "" {
		t.Fatal(summaries)
	}
	_, err = c.SetRule(ctx, alice, "")
	check(t, err)
	if h.attempts[1].Action != "cancel" {
		t.Fatal(h.attempts)
	}
	v, err := c.Add(ctx, p.Schedule{Agent: alice.Agent, Incarnation: alice.Incarnation, Kind: "cron", Spec: "* * * * *", Channel: "agent:bob:inbox"})
	check(t, err)
	if v.Recipient != "agent:bob" {
		t.Fatal(v)
	}
	h.owner.Incarnation = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := c.Cancel(ctx, alice, v.ID); !errors.As(err, &e) || e.Status != 409 {
		t.Fatal(err)
	}
	list, err := c.List(ctx, h.owner)
	check(t, err)
	if len(list) > 0 {
		t.Fatal(list)
	}
	check(t, s.cleanup(ctx))
	list, err = s.List(alice.Agent, alice.Incarnation)
	check(t, err)
	if len(list) > 0 {
		t.Fatal(list)
	}
}

func TestRestore(t *testing.T) {
	s, h, _ := setup(t)
	ctx := t.Context()
	const recipients = "agent:alice2, agent:alice ,agent:carol,agent:alice"
	const renamed = "agent:alice2,agent:bob,agent:carol,agent:bob"
	_, err := s.Add(Schedule{Agent: alice.Agent, Incarnation: alice.Incarnation, Kind: "oneshot", Spec: "2026-01-01T01:00:00Z", Recipient: recipients, MessageTemplate: "{}"})
	check(t, err)
	_, err = s.SetRule(alice.Agent, alice.Incarnation, "FREQ=DAILY")
	check(t, err)
	data, err := s.export(ctx, alice.Agent)
	check(t, err)
	h.owner = p.Owner{Agent: "bob", Incarnation: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}
	req := api.ImportRequest{OldName: "alice", Agent: "bob", Incarnation: h.owner.Incarnation, Data: data.Data}
	check(t, s.restore(ctx, req))
	rows, err := s.List("bob", h.owner.Incarnation)
	check(t, err)
	if len(rows) != 1 || rows[0].Recipient != renamed || rows[0].ID != "sch-bob-20260101000000-m000000001" {
		t.Fatal(rows)
	}
	rule, err := s.Rule("bob", h.owner.Incarnation)
	check(t, err)
	if rule.Text == "" {
		t.Fatal(rule)
	}
	row := map[string]any{"id": "alice-a", "agent": "alice", "kind": "oneshot", "spec": "2026-01-01T01:00:00Z", "recipient": recipients, "message_template": "{}", "next_fire_at": "2026-01-01T02:00:00+01:00", "created_at": "2026-01-01T00:00:00Z", "enabled": 1, "correlation_id": ""}
	req.LegacyTables = map[string][]map[string]any{"schedules": {row}}
	check(t, s.restore(ctx, req))
	req.Data = nil
	row["extra"] = 1
	if err := s.restore(ctx, req); err == nil {
		t.Fatal("extra accepted")
	}
	delete(row, "extra")
	check(t, s.restore(ctx, req))
	rows, err = s.List("bob", h.owner.Incarnation)
	check(t, err)
	if len(rows) != 1 || rows[0].Recipient != renamed || rows[0].ID != "bob-a" || rows[0].NextFireAt != "2026-01-01T01:00:00.000000000Z" {
		t.Fatal(rows)
	}
	req.Incarnation = alice.Incarnation
	if err := s.restore(ctx, req); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
}

func (h *host) Agents(context.Context) ([]api.AgentView, error) {
	return []api.AgentView{{Name: h.owner.Agent, Incarnation: h.owner.Incarnation}}, nil
}

func TestStartAndShutdown(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "scheduler-")
	check(t, err)
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "core")
	ln, err := net.Listen("unix", socket)
	check(t, err)
	accepted := make(chan struct{})
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case api.APIPrefix + "handover/scheduler_handover":
			fmt.Fprint(w, `{"ok":true,"result":{"rows":[],"next":0,"more":false,"done":false}}`)
		case api.APIPrefix + "handover/scheduler_handover/done":
			fmt.Fprint(w, `{"ok":true,"result":{"rows":[],"next":0,"more":false,"done":true}}`)
		case api.APIPrefix + "scheduler/disabled-periods":
			fmt.Fprint(w, `{"ok":true,"result":{"periods":[]}}`)
		case api.APIPrefix + "agents/alice":
			close(accepted)
			<-r.Context().Done()
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})}
	go server.Serve(ln)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := New("1.0.0")
	stopped := make(chan error, 1)
	go func() { stopped <- m.Start(ctx, modkit.Env{Workdir: dir, Core: modkit.NewClient(socket, "token")}) }()
	snapshot := t.TempDir()
	body, err := json.Marshal(api.SnapshotRequest{Dir: snapshot})
	check(t, err)
	for {
		_, err = m.Hooks[api.HookDataSnapshot](ctx, body)
		if err == nil {
			break
		}
		var e modkit.Error
		if !errors.As(err, &e) || e.Status != 503 {
			t.Fatal(err)
		}
		select {
		case err := <-stopped:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	_, err = os.Stat(filepath.Join(snapshot, "scheduler.db"))
	check(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := m.Hooks[api.HookAgentExport](context.Background(), []byte(`{"agent":"alice"}`))
		done <- err
	}()
	select {
	case <-accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	select {
	case err := <-stopped:
		check(t, err)
	case <-time.After(time.Second):
		t.Fatal("did not stop")
	}
	if err := <-done; err == nil {
		t.Fatal("agent export succeeded after cancellation")
	}
}

func TestSingletonArchive(t *testing.T) {
	for _, processed := range []bool{false, true} {
		s, h, now := setup(t)
		s.location = time.FixedZone("first", 0)
		_, err := s.SetRule(alice.Agent, alice.Incarnation, singleton)
		check(t, err)
		ctx := t.Context()
		check(t, s.tick(ctx))
		*now = now.Add(9*time.Hour + 30*time.Minute)
		h.state = "started"
		if processed {
			check(t, s.tick(ctx))
		}
		data, err := s.export(ctx, alice.Agent)
		check(t, err)
		s.location = time.FixedZone("second", -3600)
		h.owner.Incarnation = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		check(t, s.restore(ctx, api.ImportRequest{Agent: alice.Agent, Incarnation: h.owner.Incarnation, Data: data.Data}))
		check(t, s.tick(ctx))
		summary, err := s.summary(h.owner)
		check(t, err)
		if len(h.attempts) != 2 || h.attempts[1].Action != "status" || summary.ScheduleNextAt != "" {
			t.Errorf("processed %v: %v %v", processed, h.attempts, summary)
		}
	}
}
