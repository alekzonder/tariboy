package tasks

import (
	"context"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestDispatchPendingAssignsOnceAMemberBecomesEligible(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, actor, _ := engineFixture(t)
	setAgent(t, svc, "dev-1", `enabled = 0`)
	setAgent(t, svc, "dev-2", `current_goal_task_key = 'TASK-busy'`)
	task := mustCreateDev(t, svc, actor, "t")
	if task.Status != StatusOpen || task.Assignee != "" || task.WorkflowStatus != "develop" {
		t.Fatalf("created = %#v; want open and unassigned", task)
	}
	if holderOf(t, svc, task, "developers") != "" {
		t.Fatal("a holder was recorded without an assignment")
	}
	if n, err := svc.DispatchPending(ctx); err != nil || n != 0 {
		t.Fatalf("dispatch with nobody eligible = %d, %v", n, err)
	}
	signals := 0
	svc.SetGoalSignal(func() { signals++ })
	setAgent(t, svc, "dev-2", `current_goal_task_key = ''`)
	if n, err := svc.DispatchPending(ctx); err != nil || n != 1 {
		t.Fatalf("dispatch = %d, %v; want 1", n, err)
	}
	if signals == 0 {
		t.Fatal("goal signal did not fire after dispatch")
	}
	stored, err := taskByKey(ctx, svc.db, task.Key)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Status != StatusInProgress || stored.Assignee != "agent:dev-2" || stored.WorkflowStatus != "develop" ||
		stored.Revision != task.Revision+1 {
		t.Fatalf("dispatched = %#v", stored)
	}
	if holderOf(t, svc, stored, "developers") != "dev-2" {
		t.Fatal("holder not recorded")
	}
	if n := countRows(t, svc, `SELECT COUNT(*) FROM task_notification_outbox o JOIN task_events e ON e.sequence = o.event_sequence
		WHERE e.task_id = ? AND o.message_type = 'task.assigned' AND e.actor = 'system:workflow'`, task.ID); n != 1 {
		t.Fatalf("assignment notifications = %d", n)
	}
	if n, err := svc.DispatchPending(ctx); err != nil || n != 0 {
		t.Fatalf("second dispatch = %d, %v", n, err)
	}
}

// TestDispatchPendingLocalGoalOverridesStaleCoreProjection: the core's
// current_goal_task_key is an eventually consistent projection; the
// Tasks-owned task_agent_goals row is authoritative for workflow
// availability in both directions.
func TestDispatchPendingLocalGoalOverridesStaleCoreProjection(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		coreKey   string // stale projection in agents.current_goal_task_key
		localKey  string // authoritative row; "" with hasLocal=false means no row
		hasLocal  bool
		wantAgent string
	}{
		{name: "local empty beats stale busy core", coreKey: "TASK-busy", localKey: "", hasLocal: true, wantAgent: "dev-2"},
		{name: "local other goal beats stale empty core", coreKey: "", localKey: "TASK-other", hasLocal: true, wantAgent: ""},
		{name: "no local row falls back to core", coreKey: "TASK-busy", hasLocal: false, wantAgent: ""},
		{name: "no local row falls back to empty core", coreKey: "", hasLocal: false, wantAgent: "dev-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			svc, actor, _ := engineFixture(t)
			setAgent(t, svc, "dev-1", `enabled = 0`)
			setAgent(t, svc, "dev-2", `enabled = 0`)
			task := mustCreateDev(t, svc, actor, "t")
			// Only the authenticated registry has an enabled dev-2.
			registry := storetest.Open(t)
			if _, err := registry.DB.Exec(`INSERT INTO agents(name, image_ref, image_digest, enabled, goal_enabled, current_goal_task_key)
				VALUES ('dev-2', 'basic:latest', 'digest', 1, 1, ?)`, tc.coreKey); err != nil {
				t.Fatal(err)
			}
			svc.SetAgentSource(moduleapitest.NewCore(t, registry, nil, moduleapitest.TasksIdentity()))
			if tc.hasLocal {
				setLocalGoalKey(t, svc, "dev-2", tc.localKey)
			}
			want := 0
			if tc.wantAgent != "" {
				want = 1
			}
			if n, err := svc.DispatchPending(ctx); err != nil || n != want {
				t.Fatalf("dispatch = %d, %v; want %d", n, err, want)
			}
			stored, err := taskByKey(ctx, svc.db, task.Key)
			if err != nil {
				t.Fatal(err)
			}
			wantAssignee := ""
			if tc.wantAgent != "" {
				wantAssignee = "agent:" + tc.wantAgent
			}
			if stored.Assignee != wantAssignee {
				t.Fatalf("assignee = %q; want %q", stored.Assignee, wantAssignee)
			}
		})
	}
	t.Run("local this task beats stale other core", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		svc, actor, _ := engineFixture(t)
		setAgent(t, svc, "dev-1", `enabled = 0`)
		setAgent(t, svc, "dev-2", `enabled = 0`)
		task := mustCreateDev(t, svc, actor, "t")
		setAgent(t, svc, "dev-2", `enabled = 1, current_goal_task_key = 'TASK-busy'`)
		setLocalGoalKey(t, svc, "dev-2", task.Key)
		if n, err := svc.DispatchPending(ctx); err != nil || n != 1 {
			t.Fatalf("dispatch = %d, %v; want 1 (the local Goal is this task)", n, err)
		}
		stored, err := taskByKey(ctx, svc.db, task.Key)
		if err != nil {
			t.Fatal(err)
		}
		if stored.Assignee != "agent:dev-2" {
			t.Fatalf("assignee = %q; want agent:dev-2", stored.Assignee)
		}
	})
}

// TestAvailabilityCauseMatrix pins unavailableCause: exact causes, the
// priority of the old SQL CASE (deleted, disabled, halted, bare, left_pool),
// Halted (policy or idle) rather than PolicyHalted, and Goal state never
// being a cause.
func TestAvailabilityCauseMatrix(t *testing.T) {
	t.Parallel()
	key := poolKey{Queue: "DEV", Name: "developers"}
	members := poolMembership{key: {"healthy": true, "bare": true, "disabled": true,
		"policy": true, "idle": true, "ordinary": true, "out": false, "goal-off": true, "goal-busy": true,
		"disabled-halted-bare": true, "halted-bare": true, "bare-out": false, "disabled-out": false}}
	healthy := modproto.AgentView{Name: "healthy", Enabled: true, Image: "basic:latest", GoalEnabled: true}
	snap := NewAgentSnapshot([]modproto.AgentView{
		healthy,
		{Name: "bare", Enabled: true, Image: "bare:latest", GoalEnabled: true},
		{Name: "disabled", Enabled: false, Image: "basic:latest", GoalEnabled: true},
		{Name: "policy", Enabled: true, Image: "basic:latest", GoalEnabled: true, PolicyHalted: true, Halted: true},
		{Name: "idle", Enabled: true, Image: "basic:latest", GoalEnabled: true, Halted: true},
		{Name: "ordinary", Enabled: true, Image: "basic:latest", GoalEnabled: true},
		{Name: "out", Enabled: true, Image: "basic:latest", GoalEnabled: true},
		{Name: "goal-off", Enabled: true, Image: "basic:latest", GoalEnabled: false},
		{Name: "goal-busy", Enabled: true, Image: "basic:latest", GoalEnabled: true, CurrentGoalTaskKey: "DEV-9"},
		{Name: "disabled-halted-bare", Enabled: false, Image: "bare:latest", GoalEnabled: true, Halted: true},
		{Name: "halted-bare", Enabled: true, Image: "bare:latest", GoalEnabled: true, Halted: true},
		{Name: "bare-out", Enabled: true, Image: "bare:latest", GoalEnabled: true},
		{Name: "disabled-out", Enabled: false, Image: "basic:latest", GoalEnabled: true},
	}, nil)
	cases := []struct{ name, want string }{
		{"ghost", causeDeleted},
		{"healthy", ""},
		{"bare", causeBare},
		{"disabled", causeDisabled},
		{"policy", causeHalted},
		{"idle", causeHalted},
		{"ordinary", ""},
		{"out", causeLeftPool},
		{"goal-off", ""},
		{"goal-busy", ""},
		{"disabled-halted-bare", causeDisabled},
		{"halted-bare", causeHalted},
		{"bare-out", causeBare},
		{"disabled-out", causeDisabled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := unavailableCause(snap, members, key, tc.name); got != tc.want {
				t.Fatalf("unavailableCause(%s) = %q; want %q", tc.name, got, tc.want)
			}
		})
	}
	// A policy-halt flag without Halted is no halt at all: only Halted counts.
	policyOnly := NewAgentSnapshot([]modproto.AgentView{
		{Name: "policy-only", Enabled: true, Image: "basic:latest", GoalEnabled: true, PolicyHalted: true},
	}, nil)
	onlyMembers := poolMembership{key: {"policy-only": true}}
	if got := unavailableCause(policyOnly, onlyMembers, key, "policy-only"); got != "" {
		t.Fatalf("PolicyHalted alone = %q; want no cause (Halted only)", got)
	}
	// Deleted wins over every other state, membership included.
	if got := unavailableCause(snap, poolMembership{}, key, "ghost"); got != causeDeleted {
		t.Fatalf("deleted without membership = %q; want deleted", got)
	}
}

func TestDispatchPendingOrdersByPriorityAndUsesEachAgentOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, actor, _ := engineFixture(t)
	setAgent(t, svc, "dev-1", `enabled = 0`)
	setAgent(t, svc, "dev-2", `enabled = 0`)
	older := mustCreateDev(t, svc, actor, "older")
	urgent, err := svc.CreateTask(ctx, actor, CreateTaskInput{Queue: "DEV", Title: "urgent", Priority: PriorityP0})
	if err != nil {
		t.Fatal(err)
	}
	setAgent(t, svc, "dev-1", `enabled = 1`)
	if n, err := svc.DispatchPending(ctx); err != nil || n != 1 {
		t.Fatalf("dispatch = %d, %v; want 1", n, err)
	}
	gotUrgent, _ := taskByKey(ctx, svc.db, urgent.Key)
	gotOlder, _ := taskByKey(ctx, svc.db, older.Key)
	if gotUrgent.Assignee != "agent:dev-1" || gotOlder.Assignee != "" || gotOlder.Status != StatusOpen {
		t.Fatalf("urgent = %q, older = %q/%s", gotUrgent.Assignee, gotOlder.Assignee, gotOlder.Status)
	}
}

func TestDispatchPendingSkipsBlockedTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, actor, _ := engineFixture(t)
	setAgent(t, svc, "dev-1", `enabled = 0`)
	setAgent(t, svc, "dev-2", `enabled = 0`)
	task := mustCreateDev(t, svc, actor, "t")
	block := "waiting on infra"
	blocked, err := svc.UpdateTask(ctx, actor, task.Key, UpdateTaskInput{ManualBlockReason: &block, Revision: task.Revision})
	if err != nil {
		t.Fatal(err)
	}
	setAgent(t, svc, "dev-1", `enabled = 1`)
	if n, err := svc.DispatchPending(ctx); err != nil || n != 0 {
		t.Fatalf("dispatch of a blocked task = %d, %v", n, err)
	}
	stored, _ := taskByKey(ctx, svc.db, task.Key)
	if stored.WorkflowStatus != "develop" || stored.Status != StatusOpen {
		t.Fatalf("blocked task = %#v", stored)
	}
	clear := ""
	if _, err := svc.UpdateTask(ctx, actor, task.Key, UpdateTaskInput{ManualBlockReason: &clear, Revision: blocked.Revision}); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.DispatchPending(ctx); err != nil || n != 1 {
		t.Fatalf("dispatch after unblocking = %d, %v", n, err)
	}
}

func TestDispatchPendingSkipsPausedTasks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	svc, actor, _ := engineFixture(t)
	setAgent(t, svc, "dev-1", `enabled = 0`)
	setAgent(t, svc, "dev-2", `enabled = 0`)
	task := mustCreateDev(t, svc, actor, "t")
	forceTask(t, svc, task, `workflow_paused_reason = 'idle_iterations'`)
	setAgent(t, svc, "dev-1", `enabled = 1`)
	if n, err := svc.DispatchPending(ctx); err != nil || n != 0 {
		t.Fatalf("dispatch of a paused task = %d, %v", n, err)
	}
}
