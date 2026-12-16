package tasks

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeAgentSource is a recording agentSnapshotSource over a fixed projection.
type fakeAgentSource struct {
	agents      []modproto.AgentView
	groups      []modproto.GroupView
	agentsCalls int
	groupsCalls int
	groupsErr   error
}

func (f *fakeAgentSource) Agents(context.Context) ([]modproto.AgentView, error) {
	f.agentsCalls++
	return f.agents, nil
}

func (f *fakeAgentSource) Groups(context.Context) ([]modproto.GroupView, error) {
	f.groupsCalls++
	return f.groups, f.groupsErr
}

// dbAgentSource reads the projection from the agents and groups tables over
// the given pool, the way the module API handlers do over the read pool.
type dbAgentSource struct{ db *sql.DB }

func (s dbAgentSource) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name, enabled, "group", image_ref, goal_enabled, current_goal_task_key,
			error_reason, status_message FROM agents ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modproto.AgentView
	for rows.Next() {
		var v modproto.AgentView
		var enabled, goalEnabled int
		var errorReason, statusMessage string
		if err := rows.Scan(&v.Name, &enabled, &v.Group, &v.Image, &goalEnabled, &v.CurrentGoalTaskKey,
			&errorReason, &statusMessage); err != nil {
			return nil, err
		}
		v.Enabled = enabled != 0
		v.GoalEnabled = goalEnabled != 0
		// Mirror agent.ModuleView: a policy halt, or any halt (idle included).
		v.PolicyHalted = errorReason != ""
		v.Halted = v.PolicyHalted || strings.HasPrefix(statusMessage, "idle_limit")
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s dbAgentSource) Groups(ctx context.Context) ([]modproto.GroupView, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modproto.GroupView
	for rows.Next() {
		var v modproto.GroupView
		if err := rows.Scan(&v.Name); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func TestAgentSnapshotPureAccessors(t *testing.T) {
	t.Parallel()
	agents := []modproto.AgentView{
		{Name: "worker", Group: "dev-team", CurrentGoalTaskKey: "TASK-1"},
		{Name: "lead", Group: ""},
	}
	groups := []modproto.GroupView{{Name: "dev-team"}, {Name: "empty-group"}, {Name: "dev-team"}}
	snap := NewAgentSnapshot(agents, groups)
	if !snap.Exists("worker") || snap.Exists("ghost") {
		t.Fatalf("Exists worker=%v ghost=%v; want true/false", snap.Exists("worker"), snap.Exists("ghost"))
	}
	if got := snap.Group("worker"); got != "dev-team" {
		t.Fatalf("Group(worker) = %q; want dev-team", got)
	}
	if got := snap.Group("ghost"); got != "" {
		t.Fatalf("Group(ghost) = %q; want empty", got)
	}
	view, ok := snap.View("worker")
	if !ok || view.Group != "dev-team" || view.CurrentGoalTaskKey != "TASK-1" {
		t.Fatalf("View(worker) = %+v, %v", view, ok)
	}
	if _, ok := snap.View("ghost"); ok {
		t.Fatal("View(ghost) ok; want not ok")
	}
	if got, want := snap.GroupNames(), []string{"dev-team", "empty-group"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("GroupNames = %v; want %v", got, want)
	}
	// The snapshot is immutable: later input and returned copies do not move it.
	agents[0].Group = "changed"
	groups[0].Name = "changed"
	view.Group = "changed"
	if snap.Group("worker") != "dev-team" || !reflect.DeepEqual(snap.GroupNames(), []string{"dev-team", "empty-group"}) {
		t.Fatalf("snapshot moved with its inputs: group=%q names=%v", snap.Group("worker"), snap.GroupNames())
	}
}

func TestAgentSnapshotWithCurrentGoalsOverlay(t *testing.T) {
	t.Parallel()
	snap := NewAgentSnapshot(
		[]modproto.AgentView{{Name: "a", CurrentGoalTaskKey: "TASK-old"}, {Name: "b", CurrentGoalTaskKey: "TASK-b"}},
		nil)
	over := snap.WithCurrentGoals(map[string]string{"a": ""})
	if got := over.CurrentGoal("a"); got != "" {
		t.Fatalf("CurrentGoal(a) with an empty overlay row = %q; want empty override", got)
	}
	if got := over.CurrentGoal("b"); got != "TASK-b" {
		t.Fatalf("CurrentGoal(b) without a row = %q; want projection fallback TASK-b", got)
	}
	if got := snap.CurrentGoal("a"); got != "TASK-old" {
		t.Fatalf("original CurrentGoal(a) = %q; want TASK-old (overlay must not mutate)", got)
	}
	if got := over.CurrentGoal("ghost"); got != "" {
		t.Fatalf("CurrentGoal(ghost) = %q; want empty", got)
	}
}

func TestSnapshotPrincipalsSortedUnion(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	src := &fakeAgentSource{
		agents: []modproto.AgentView{
			{Name: "worker", Group: "dev-team"},
			{Name: "lead", Group: "dev-team"},
			{Name: "solo", Group: ""},
			{Name: "ops-1", Group: "ops"},
		},
		groups: []modproto.GroupView{{Name: "empty-group"}, {Name: "ops"}},
	}
	svc.SetAgentSource(src)
	info, err := svc.Principals(context.Background(), CustomerActor("customer"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Customer != "user:customer" {
		t.Fatalf("customer = %q; want user:customer", info.Customer)
	}
	if want := []string{"lead", "ops-1", "solo", "worker"}; !reflect.DeepEqual(info.Agents, want) {
		t.Fatalf("agents = %v; want %v", info.Agents, want)
	}
	if want := []string{"dev-team", "empty-group", "ops"}; !reflect.DeepEqual(info.Groups, want) {
		t.Fatalf("groups = %v; want %v", info.Groups, want)
	}
	if src.agentsCalls != 1 || src.groupsCalls != 1 {
		t.Fatalf("source calls agents=%d groups=%d; want 1/1", src.agentsCalls, src.groupsCalls)
	}
}

func TestSnapshotMentionsAndExplicitAsk(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	src := &fakeAgentSource{agents: []modproto.AgentView{{Name: "worker"}}}
	svc.SetAgentSource(src)
	ctx := context.Background()
	customer := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "SNAP", Name: "Snap"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "SNAP", Title: "snap"})
	if err != nil {
		t.Fatal(err)
	}
	// A deleted/unknown mention is plain text; an existing one opens a wait.
	result, err := svc.AddComment(ctx, customer, task.Key, AddCommentInput{
		Body: "ask @agent:ghost and @agent:worker please"})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitPrincipalsOf(result); !reflect.DeepEqual(got, []string{"agent:worker"}) {
		t.Fatalf("waits = %v; want [agent:worker]", got)
	}
	// An explicit unknown ask is an error.
	_, err = svc.AddComment(ctx, customer, task.Key, AddCommentInput{
		Body: "question", askPrincipal: "agent:ghost"})
	if ErrorCode(err) != "principal_not_found" {
		t.Fatalf("explicit unknown ask = %v (%q); want principal_not_found", err, ErrorCode(err))
	}
	if src.agentsCalls == 0 {
		t.Fatal("snapshot source never consulted for mentions")
	}
}

func TestSnapshotPoolRebindReportsMissingAgent(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	src := &fakeAgentSource{agents: []modproto.AgentView{{Name: "dev-1"}}}
	svc.SetAgentSource(src)
	ctx := context.Background()
	customer := CustomerActor("customer")
	seedAgent(t, svc, "dev-1", "")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "DEV", Name: "Dev"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RebindAgentPool(ctx, customer, "DEV", "devs", []string{"dev-1", "ghost"}, 0, "pool-snap"); ErrorCode(err) != "agent_not_found" {
		t.Fatalf("rebind with ghost = %v (%q); want agent_not_found", err, ErrorCode(err))
	}
	if _, err := svc.RebindAgentPool(ctx, customer, "DEV", "devs", []string{"dev-1"}, 0, "pool-snap-ok"); err != nil {
		t.Fatalf("rebind with member = %v; want nil", err)
	}
}

func TestSnapshotGroupsUnavailable(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	src := &fakeAgentSource{
		agents: []modproto.AgentView{{Name: "worker", Group: "dev-team"}},
		groups: []modproto.GroupView{{Name: "dev-team"}},
	}
	svc.SetAgentSource(src)
	ctx := t.Context()
	customer, worker := CustomerActor("customer"), AgentActor("worker")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "GRP", Name: "Group"}); err != nil {
		t.Fatal(err)
	}
	grouped, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "GRP", Title: "grouped", Group: "dev-team"})
	if err != nil {
		t.Fatal(err)
	}
	src.groupsErr = &modkit.CoreError{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable}
	info, err := svc.Principals(ctx, customer)
	if err != nil || len(info.Groups) != 0 || !reflect.DeepEqual(info.Agents, []string{"worker"}) {
		t.Fatalf("principals during outage = %+v, %v", info, err)
	}
	if _, err := svc.GetTask(ctx, worker, grouped.Key); ErrorCode(err) != "not_found" {
		t.Fatalf("group access during outage = %v", err)
	}
	direct, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "GRP", Title: "assigned", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if detail, err := svc.GetTask(ctx, worker, direct.Key); err != nil || detail.Task.Access != "write" {
		t.Fatalf("direct assignment = %q, %v", detail.Task.Access, err)
	}
	src.groupsErr = &modkit.CoreError{Status: http.StatusServiceUnavailable, Code: "other"}
	if _, err := svc.GetTask(ctx, worker, direct.Key); !errors.Is(err, src.groupsErr) {
		t.Fatalf("other error = %v", err)
	}
	src.groupsErr = nil
	if detail, err := svc.GetTask(ctx, worker, grouped.Key); err != nil || detail.Task.Access != "write" {
		t.Fatalf("restored group access = %q, %v", detail.Task.Access, err)
	}
}

func TestSnapshotGroupVisibilityAndCrossQueue(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	src := &fakeAgentSource{
		agents: []modproto.AgentView{{Name: "worker", Group: "dev-team"}, {Name: "outsider", Group: "other"}},
	}
	svc.SetAgentSource(src)
	ctx := context.Background()
	customer := CustomerActor("customer")
	for _, q := range []CreateQueueInput{{Prefix: "GRP", Name: "Group"}, {Prefix: "CRQ", Name: "Cross"}} {
		if _, err := svc.CreateQueue(ctx, customer, q); err != nil {
			t.Fatal(err)
		}
	}
	grouped, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "GRP", Title: "grouped", Group: "dev-team"})
	if err != nil {
		t.Fatal(err)
	}
	detail, err := svc.GetTask(ctx, AgentActor("worker"), grouped.Key)
	if err != nil || detail.Task.Access != "write" {
		t.Fatalf("group member = %q, %v; want write", detail.Task.Access, err)
	}
	if _, err := svc.GetTask(ctx, AgentActor("outsider"), grouped.Key); ErrorCode(err) != "not_found" {
		t.Fatalf("non-member = %v; want not_found", err)
	}
	// Cross-queue: the child's assignee writes the child and sees no parent,
	// while the child's author keeps read-only context on the child alone.
	parent, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "GRP", Title: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "CRQ", Title: "child", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	forceTask(t, svc, child, `parent_id = ?`, parent.ID)
	detail, err = svc.GetTask(ctx, AgentActor("worker"), child.Key)
	if err != nil || detail.Task.Access != "write" {
		t.Fatalf("cross-queue assignee child = %q, %v; want write", detail.Task.Access, err)
	}
	if _, err := svc.GetTask(ctx, AgentActor("worker"), parent.Key); ErrorCode(err) != "not_found" {
		t.Fatalf("cross-queue assignee parent = %v; want not_found", err)
	}
	// A group in the child's queue does not pull the other queue's parent in:
	// grouped access stays inside its own queue's tasks.
	if _, err := svc.GetTask(ctx, AgentActor("worker"), grouped.Key); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotCustomerActorSkipsFetchAndAgentLoadsOnce(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	src := &fakeAgentSource{agents: []modproto.AgentView{{Name: "worker", Group: "dev-team"}}}
	svc.SetAgentSource(src)
	ctx := context.Background()
	customer := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "LD", Name: "Load"}); err != nil {
		t.Fatal(err)
	}
	task, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "LD", Title: "load", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	src.agentsCalls, src.groupsCalls = 0, 0
	if _, err := svc.GetTask(ctx, customer, task.Key); err != nil {
		t.Fatal(err)
	}
	if src.agentsCalls != 0 || src.groupsCalls != 0 {
		t.Fatalf("customer read fetched agents=%d groups=%d; want 0/0", src.agentsCalls, src.groupsCalls)
	}
	if _, err := svc.GetTask(ctx, AgentActor("worker"), task.Key); err != nil {
		t.Fatal(err)
	}
	if src.agentsCalls != 1 || src.groupsCalls != 1 {
		t.Fatalf("agent read fetched agents=%d groups=%d; want 1/1", src.agentsCalls, src.groupsCalls)
	}
}

func TestSnapshotLoadsWhileWriterHeld(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	st := coreOf(svc)
	seedAgent(t, svc, "reader-agent", "dev-team")
	// A held writer on the single write connection must not block the
	// snapshot route, which reads through the read pool the way the module
	// API's agent projection does.
	tx, err := st.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE agents SET "group" = "group" WHERE name = 'reader-agent'`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	snap, err := svc.core.snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Exists("reader-agent") || snap.Group("reader-agent") != "dev-team" {
		t.Fatalf("snapshot under held writer = exists %v group %q; want reader-agent/dev-team",
			snap.Exists("reader-agent"), snap.Group("reader-agent"))
	}
}

// errAgentSource fails every read and counts its calls.
type errAgentSource struct {
	err         error
	agentsCalls int
	groupsCalls int
}

func (f *errAgentSource) Agents(context.Context) ([]modproto.AgentView, error) {
	f.agentsCalls++
	return nil, f.err
}

func (f *errAgentSource) Groups(context.Context) ([]modproto.GroupView, error) {
	f.groupsCalls++
	return nil, f.err
}

func (f *errAgentSource) calls() int { return f.agentsCalls + f.groupsCalls }

// A service with no agent source configured fails closed: explicit
// consumers answer the configuration error instead of an empty registry,
// and no transaction starts (nothing is written).
func TestSnapshotNilSourceFailsClosed(t *testing.T) {
	t.Parallel()
	st := taskstest.Open(t)
	svc := NewService(st.DB, "customer", nil)
	ctx := context.Background()
	customer := CustomerActor("customer")
	if _, err := svc.CreateQueue(ctx, customer, CreateQueueInput{Prefix: "NIL", Name: "Nil"}); err != nil {
		t.Fatal(err)
	}
	created, err := svc.CreateTask(ctx, customer, CreateTaskInput{Queue: "NIL", Title: "nil source"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Principals(ctx, customer); !errors.Is(err, errNoAgentSource) {
		t.Fatalf("Principals with no source = %v; want errNoAgentSource", err)
	}
	if _, err := svc.AddComment(ctx, customer, created.Key, AddCommentInput{Body: "ask @agent:worker"}); !errors.Is(err, errNoAgentSource) {
		t.Fatalf("AddComment with no source = %v; want errNoAgentSource", err)
	}
	if _, err := svc.RebindAgentPool(ctx, customer, "NIL", "devs", []string{"worker"}, 0, "nil-pool"); !errors.Is(err, errNoAgentSource) {
		t.Fatalf("RebindAgentPool with no source = %v; want errNoAgentSource (not agent_not_found)", err)
	}
	var comments, pools int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM task_comments`).Scan(&comments); err != nil {
		t.Fatal(err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM task_agent_pools`).Scan(&pools); err != nil {
		t.Fatal(err)
	}
	if comments != 0 || pools != 0 {
		t.Fatalf("writes after nil-source failures: comments=%d pools=%d; want 0/0", comments, pools)
	}
}

// The customer-only helpers authorize purely: a forbidden actor gets the
// canonical 403 with zero source calls, even when the source is nil or
// failing, and an empty principal gets the identity error.
func TestRequireHelpersAuthorizePurely(t *testing.T) {
	t.Parallel()
	sources := map[string]agentSnapshotSource{
		"nil":     nil,
		"failing": &errAgentSource{err: errors.New("core down")},
	}
	for name, src := range sources {
		t.Run(name, func(t *testing.T) {
			svc := NewService(taskstest.Open(t).DB, "customer", nil)
			if src != nil {
				svc.SetAgentSource(src)
			}
			calls := func() int {
				if es, ok := src.(*errAgentSource); ok {
					return es.calls()
				}
				return 0
			}
			agent := AgentActor("worker")
			if err := svc.requireCustomer(agent); ErrorCode(err) != "forbidden" || ErrorStatus(err) != 403 {
				t.Fatalf("requireCustomer(agent) = %v (%q/%d); want canonical 403 forbidden", err, ErrorCode(err), ErrorStatus(err))
			}
			if err := svc.requireWorkflowAdmin(agent); ErrorCode(err) != "forbidden" || ErrorStatus(err) != 403 {
				t.Fatalf("requireWorkflowAdmin(agent) = %v (%q/%d); want canonical 403 forbidden", err, ErrorCode(err), ErrorStatus(err))
			}
			if err := svc.requireWorkflowOperator(agent); ErrorCode(err) != "forbidden" || ErrorStatus(err) != 403 {
				t.Fatalf("requireWorkflowOperator(agent) = %v (%q/%d); want canonical 403 forbidden", err, ErrorCode(err), ErrorStatus(err))
			}
			if err := svc.requireOperator(agent); ErrorCode(err) != "forbidden" || ErrorStatus(err) != 403 {
				t.Fatalf("requireOperator(agent) = %v (%q/%d); want canonical 403 forbidden", err, ErrorCode(err), ErrorStatus(err))
			}
			if got := calls(); got != 0 {
				t.Fatalf("source calls for forbidden actors = %d; want 0", got)
			}
			empty := Actor{}
			if err := svc.requireCustomer(empty); err == nil || err.Error() != "actor identity is required" {
				t.Fatalf("requireCustomer(empty) = %v; want actor identity is required", err)
			}
			if got := calls(); got != 0 {
				t.Fatalf("source calls for empty actor = %d; want 0", got)
			}
			// The entry point agrees: a forbidden pool rebind loads nothing.
			if _, err := svc.RebindAgentPool(context.Background(), agent, "DEV", "devs", []string{"worker"}, 0, "pure-pool"); ErrorCode(err) != "forbidden" {
				t.Fatalf("RebindAgentPool(agent) = %v (%q); want forbidden", err, ErrorCode(err))
			}
			if got := calls(); got != 0 {
				t.Fatalf("source calls for forbidden rebind = %d; want 0", got)
			}
		})
	}
}
