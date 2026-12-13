package tasksmodule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	coregroups "github.com/alekzonder/tariboy/internal/groups"
	"github.com/alekzonder/tariboy/internal/mail"
	"github.com/alekzonder/tariboy/internal/mail/storedir"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func TestRuntimeRedeliveryAudit(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"normal", "dead", "unavailable", "lost", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			testRuntimeRedeliveryAudit(t, mode)
		})
	}
}

func testRuntimeRedeliveryAudit(t *testing.T, mode string) {
	t.Helper()
	st := storetest.Open(t)
	r := openTestRuntime(t, runtimeTestConfig(t, st))
	seedAgent(t, r.goalStore, "worker", goalNow.Add(-time.Hour))
	seedTask(t, r.goalStore, "T-1", "agent:worker", "P0", "in_progress", store.FormatTime(goalNow.Add(-time.Hour)))
	execGoalSQL(t, r.goalStore, `UPDATE agents SET goal_delivery_cooldown_s=901, messages_max_queue=1 WHERE name='worker'`)
	seedIteration(t, st, "old", agent.IterationTimeout, goalNow.Add(-2*time.Hour))
	seedIteration(t, st, "latest", agent.IterationHarnessError, goalNow.Add(-time.Hour))
	r.goal.clock = func() time.Time { return goalNow }
	m := mail.New(st, r.goal.clock, storedir.New(st, "customer"))
	if mode == "dead" {
		if _, err := m.Send(mail.Letter{From: "user:customer", To: "agent:worker", Body: "fill inbox"}); err != nil {
			t.Fatal(err)
		}
	}
	tokens, token := embeddedTasksToken(t)
	var requests, attempts atomic.Int32
	api := moduleapi.New(moduleapi.Config{
		Removing: store.NewAgentReferences(st).Removing,
		Tokens:   tokens, Mail: m, Agents: moduleapi.NewStoreReader(agent.NewStore(st), coregroups.NewStore(st, time.Now)),
		AuditRedelivery: func(name string, req modproto.RedeliveryAuditRequest) {
			attempts.Add(1)
			want := modproto.RedeliveryAuditRequest{IterationID: "latest", Subject: "T-1", Failures: 2, PauseS: 901, LastStatus: "harness_error"}
			if name != "worker" || req != want {
				t.Errorf("audit %s %+v, want worker %+v", name, req, want)
			}
		},
	})
	t.Cleanup(api.StopOperations)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	disconnected := make(chan bool, 1)
	core := moduleapitest.Serve(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != modproto.APIPrefix+"agents/worker/audit/redelivery" {
			api.ServeHTTP(w, req)
			return
		}
		requests.Add(1)
		probe, release := context.WithTimeout(req.Context(), time.Second)
		defer release()
		state, found, err := readGoalState(probe, st.DB, modproto.AgentView{Name: "worker"})
		if err != nil || !found || state.LastDeliveryAt != store.FormatTime(goalNow) || state.CurrentTaskKey != "T-1" {
			t.Errorf("writer unavailable or delivery not committed at audit: %+v, %v", state, err)
		}
		switch mode {
		case "unavailable":
			http.Error(w, "private-marker", http.StatusServiceUnavailable)
		case "lost", "cancel":
			api.ServeHTTP(httptest.NewRecorder(), req)
			if mode == "lost" {
				panic(http.ErrAbortHandler)
			}
			cancel()
			select {
			case <-req.Context().Done():
				disconnected <- true
			case <-time.After(time.Second):
				disconnected <- false
			}
		default:
			api.ServeHTTP(w, req)
		}
	}), token)
	r.Bind(t.Context(), t.Context(), core)
	r.customerEvents.closeAdopted()
	// A Goal configuration completion would hold this cursor on any returned error.
	event := modproto.Event{Type: modproto.EventAgentConfigChanged, Seq: 1, Agent: "worker", Data: map[string]any{"field": "goal_enabled", "enabled": true, "goal_config_revision": 1}}
	if mode == "normal" {
		event.Type = modproto.EventIterationFinished
		event.Data = map[string]any{"iteration": "old", "finished_at": store.FormatTime(goalNow.Add(-2 * time.Hour)), "status": "timeout"}
	}
	if err := r.iterationEvents.applyEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if got, err := r.service.EventCursor(iterationCursor); err != nil || got != 1 {
		t.Fatalf("cursor = %d, %v", got, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("audit requests = %d, want one", requests.Load())
	}
	if mode == "cancel" {
		select {
		case ok := <-disconnected:
			if !ok {
				t.Fatal("audit held the reader past cancellation")
			}
		case <-time.After(time.Second):
			t.Fatal("audit did not observe cancellation")
		}
	}
	letters := goalLetters(t, m, "worker")
	wantLetters, wantClosed := 1, 1
	if mode == "dead" {
		wantLetters, wantClosed = 2, 0
	}
	if len(letters) != wantLetters || letters[0].Data["reason"] != "retry" || (letters[0].DeadReason == "queue_limit") != (mode == "dead") {
		t.Fatalf("letters = %+v", letters)
	}
	if n, err := core.CloseMail(t.Context(), iterationEndClose(t, st, "latest", goalNow)); err != nil || n != wantClosed {
		t.Fatalf("closed %d retry letters, want %d, err %v", n, wantClosed, err)
	}
	// Past the cooldown, even a closed or dead letter prevents a second attempt.
	r.goal.clock = func() time.Time { return goalNow.Add(time.Hour) }
	if err := r.goal.Reconcile(t.Context(), "worker", ""); err != nil {
		t.Fatal(err)
	}
	if len(goalLetters(t, m, "worker")) != len(letters) || requests.Load() != 1 {
		t.Error("redelivered or retried audit")
	}
	want := int32(1)
	if mode == "unavailable" {
		want = 0
	}
	if attempts.Load() != want {
		t.Fatalf("core attempts = %d, want %d", attempts.Load(), want)
	}
}
