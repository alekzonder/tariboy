package tasks

import (
	"context"
	"testing"
)

const assignedNotifications = `SELECT COUNT(*) FROM task_notification_outbox o JOIN task_events e ON e.sequence = o.event_sequence
	WHERE e.task_id = ? AND o.message_type = 'task.assigned' AND o.channel = ?`

func TestReassignWorkflowHandsThePoolStatusToTheChosenMember(t *testing.T) {
	t.Parallel()
	svc, actor, task := requestFixture(t)
	ctx := context.Background()
	setCounters(t, svc, task)
	if _, err := svc.AddComment(ctx, AgentActor("dev-1"), task.Key, AddCommentInput{Body: "@user:customer which API?"}); err != nil {
		t.Fatal(err)
	}
	signals := 0
	svc.SetGoalSignal(func() { signals++ })
	got, err := svc.ReassignWorkflow(ctx, actor, task.Key, " dev-2 ")
	if err != nil {
		t.Fatal(err)
	}
	if signals == 0 {
		t.Fatal("no goal signal after reassign")
	}
	if got.Assignee != "agent:dev-2" || got.Status != StatusInProgress || got.WaitingOn != "" ||
		got.WorkflowStatus != "develop" || got.Access != "write" {
		t.Fatalf("reassigned = %#v", got)
	}
	if agent, released := holderRow(t, svc, task, "developers"); agent != "dev-2" || released {
		t.Fatalf("holder = %s released %v", agent, released)
	}
	if c := visitCounters(t, svc, task); c[0] != 0 || c[1] != 0 {
		t.Fatalf("counters = %v", c)
	}
	if waits := openWaitRows(t, svc, task); len(waits) != 0 {
		t.Fatalf("waits = %#v", waits)
	}
	payload := eventPayload(t, svc, task, "workflow.reassigned")
	if payload["from"] != "agent:dev-1" || payload["to"] != "agent:dev-2" || payload["pool"] != "developers" ||
		payload["actor"] != "user:customer" || payload["status"] != "develop" {
		t.Fatalf("reassigned payload = %v", payload)
	}
	if n := countRows(t, svc, assignedNotifications, task.ID, notificationRecipient("agent:dev-2")); n != 1 {
		t.Fatalf("assignment notifications to dev-2 = %d", n)
	}
	if _, err := svc.Advance(ctx, AgentActor("dev-1"), task.Key, AdvanceInput{Outcome: "ask"}); ErrorCode(err) != "not_found" {
		t.Fatalf("old holder advance: %v", err)
	}
}

func TestReassignWorkflowAssignsAnUnassignedTask(t *testing.T) {
	t.Parallel()
	svc, actor, _ := requestFixture(t)
	ctx := context.Background()
	// With no member free for Goal, dispatch leaves the new task unassigned.
	setAgent(t, svc, "dev-2", `goal_enabled = 0`)
	waiting, err := taskByKey(ctx, svc.db, mustCreateDev(t, svc, actor, "waiting").Key)
	if err != nil {
		t.Fatal(err)
	}
	if waiting.Assignee != "" || waiting.Status != StatusOpen {
		t.Fatalf("waiting = %#v", waiting)
	}
	got, err := svc.ReassignWorkflow(ctx, actor, waiting.Key, "dev-2")
	if err != nil {
		t.Fatal(err)
	}
	if got.Assignee != "agent:dev-2" || got.Status != StatusInProgress || got.WorkflowStatus != "develop" {
		t.Fatalf("assigned = %#v", got)
	}
	if agent, released := holderRow(t, svc, waiting, "developers"); agent != "dev-2" || released {
		t.Fatalf("holder = %s released %v", agent, released)
	}
	payload := eventPayload(t, svc, waiting, "workflow.reassigned")
	if payload["from"] != "" || payload["to"] != "agent:dev-2" {
		t.Fatalf("reassigned payload = %v", payload)
	}
	if n := countRows(t, svc, assignedNotifications, waiting.ID, notificationRecipient("agent:dev-2")); n != 1 {
		t.Fatalf("assignment notifications to dev-2 = %d", n)
	}
}

func TestReassignWorkflowToTheHolderChangesNothing(t *testing.T) {
	t.Parallel()
	svc, actor, task := requestFixture(t)
	got, err := svc.ReassignWorkflow(context.Background(), actor, task.Key, "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Assignee != "agent:dev-1" || got.Revision != task.Revision {
		t.Fatalf("got = %#v", got)
	}
	if n := countRows(t, svc, `SELECT COUNT(*) FROM task_events WHERE task_id = ? AND kind = 'workflow.reassigned'`, task.ID); n != 0 {
		t.Fatalf("reassigned events = %d", n)
	}
}

func TestReassignedHolderIsStickyWhenTheStatusComesBack(t *testing.T) {
	t.Parallel()
	svc, actor, task := requestFixture(t)
	if _, err := svc.ReassignWorkflow(context.Background(), actor, task.Key, "dev-2"); err != nil {
		t.Fatal(err)
	}
	enter(t, svc, task.Key, "review", "ready")
	if back := enter(t, svc, task.Key, "develop", "changes"); back.Assignee != "agent:dev-2" {
		t.Fatalf("back in develop = %#v", back)
	}
}

// TestReassignWorkflowAvailabilityCauses pins the exact agent_unavailable
// status, code, data and text for every availability cause, and that Goal
// state (disabled, another current Goal) is eligibility, never a cause.
func TestReassignWorkflowAvailabilityCauses(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		setup     func(t *testing.T, svc *Service)
		wantCause string
	}{
		{"deleted", func(t *testing.T, svc *Service) {
			dropPoolMember(t, svc, "dev-2")
			deleteAgent(t, svc, "dev-2")
		}, causeDeleted},
		{"disabled", func(t *testing.T, svc *Service) { setAgent(t, svc, "dev-2", `enabled = 0`) }, causeDisabled},
		{"bare", func(t *testing.T, svc *Service) { setAgent(t, svc, "dev-2", `image_ref = 'bare:latest'`) }, causeBare},
		{"policy halted", func(t *testing.T, svc *Service) { setAgent(t, svc, "dev-2", `error_reason = 'boom'`) }, causeHalted},
		{"idle halted", func(t *testing.T, svc *Service) {
			setAgent(t, svc, "dev-2", `status_message = 'idle_limit (3 idle iterations)'`)
		}, causeHalted},
		{"left pool", func(t *testing.T, svc *Service) { dropPoolMember(t, svc, "dev-2") }, causeLeftPool},
		{"out of pool", func(t *testing.T, svc *Service) {}, causeLeftPool},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, actor, task := requestFixture(t)
			name := "dev-2"
			if tc.name == "out of pool" {
				name = "reviewer-1"
			}
			tc.setup(t, svc)
			_, err := svc.ReassignWorkflow(context.Background(), actor, task.Key, name)
			if ErrorCode(err) != "agent_unavailable" || ErrorStatus(err) != 409 {
				t.Fatalf("err = %v (%q/%d); want 409 agent_unavailable", err, ErrorCode(err), ErrorStatus(err))
			}
			e, ok := err.(*Error)
			if !ok {
				t.Fatalf("err type %T; want *Error", err)
			}
			wantMsg := "agent " + name + " cannot take status develop of pool developers: " + tc.wantCause
			if e.Msg != wantMsg {
				t.Fatalf("msg = %q; want %q", e.Msg, wantMsg)
			}
			if e.Data["agent"] != name || e.Data["pool"] != "developers" || e.Data["cause"] != tc.wantCause {
				t.Fatalf("data = %v; want agent=%s pool=developers cause=%s", e.Data, name, tc.wantCause)
			}
			if got := storedTask(t, svc, task.Key); got.Assignee != "agent:dev-1" {
				t.Fatalf("refusal changed the task: %#v", got)
			}
		})
	}
	// Goal disabled or another current Goal makes a member non-free for
	// dispatch, but reassign (availability only) still succeeds.
	for _, setup := range []string{`goal_enabled = 0`, `current_goal_task_key = 'DEV-999'`} {
		svc, actor, task := requestFixture(t)
		setAgent(t, svc, "dev-2", setup)
		got, err := svc.ReassignWorkflow(context.Background(), actor, task.Key, "dev-2")
		if err != nil || got.Assignee != "agent:dev-2" {
			t.Fatalf("%s: reassign = %#v, %v; want dev-2 (Goal state is not an availability cause)", setup, got, err)
		}
	}
	// An ordinary status line is not a halt.
	svc, actor, task := requestFixture(t)
	setAgent(t, svc, "dev-2", `status_message = 'working on it'`)
	if got, err := svc.ReassignWorkflow(context.Background(), actor, task.Key, "dev-2"); err != nil || got.Assignee != "agent:dev-2" {
		t.Fatalf("ordinary status: reassign = %#v, %v; want dev-2", got, err)
	}
}

func TestReassignWorkflowRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, actor, task := requestFixture(t)
	if _, err := svc.ReassignWorkflow(ctx, AgentActor("dev-1"), task.Key, "dev-2"); ErrorCode(err) != "forbidden" {
		t.Fatalf("agent: %v", err)
	}
	if _, err := svc.ReassignWorkflow(ctx, actor, task.Key, " "); ErrorCode(err) != "invalid_agent" {
		t.Fatalf("empty agent: %v", err)
	}
	if _, err := svc.ReassignWorkflow(ctx, actor, task.Key, "reviewer-1"); ErrorCode(err) != "agent_unavailable" {
		t.Fatalf("out of pool: %v", err)
	}
	if _, err := svc.ReassignWorkflow(ctx, actor, task.Key, "ghost"); ErrorCode(err) != "agent_unavailable" {
		t.Fatalf("unknown agent: %v", err)
	}
	for _, assignments := range []string{`enabled = 0`, `error_reason = 'boom'`} {
		setAgent(t, svc, "dev-2", assignments)
		_, err := svc.ReassignWorkflow(ctx, actor, task.Key, "dev-2")
		if ErrorCode(err) != "agent_unavailable" {
			t.Fatalf("%s: %v", assignments, err)
		}
		setAgent(t, svc, "dev-2", `enabled = 1, error_reason = ''`)
	}
	pause(t, svc, task.Key, PauseIdleIterations, "")
	if _, err := svc.ReassignWorkflow(ctx, actor, task.Key, "dev-2"); ErrorCode(err) != "workflow_paused" {
		t.Fatalf("paused: %v", err)
	}
	if got := storedTask(t, svc, task.Key); got.Assignee != "agent:dev-1" {
		t.Fatalf("refusals changed the task: %#v", got)
	}
	for _, status := range []string{"approval", "merge", "done"} {
		svc, actor, task := requestFixture(t)
		enter(t, svc, task.Key, status, "")
		if _, err := svc.ReassignWorkflow(ctx, actor, task.Key, "dev-2"); ErrorCode(err) != "invalid_status_owner" {
			t.Fatalf("%s: %v", status, err)
		}
	}
	runSvc, runActor, runTask, _ := runFixture(t)
	advanceApprove(t, runSvc, runActor, runTask)
	if _, err := runSvc.ReassignWorkflow(ctx, runActor, runTask.Key, "reviewer-1"); ErrorCode(err) != "transition_pending" {
		t.Fatalf("pending: %v", err)
	}
}
