package tasks

import (
	"context"
	"database/sql"
	"reflect"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

// fakeAgentSource is a recording agentSnapshotSource over a fixed projection.
type fakeAgentSource struct {
	agents      []modproto.AgentView
	groups      []modproto.GroupView
	agentsCalls int
	groupsCalls int
}

func (f *fakeAgentSource) Agents(context.Context) ([]modproto.AgentView, error) {
	f.agentsCalls++
	return f.agents, nil
}

func (f *fakeAgentSource) Groups(context.Context) ([]modproto.GroupView, error) {
	f.groupsCalls++
	return f.groups, nil
}

// dbAgentSource reads the projection from the agents and groups tables over
// the given pool, the way the module API handlers do over the read pool.
type dbAgentSource struct{ db *sql.DB }

func (s dbAgentSource) Agents(ctx context.Context) ([]modproto.AgentView, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT name, enabled, "group", image_ref, goal_enabled, current_goal_task_key FROM agents ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []modproto.AgentView
	for rows.Next() {
		var v modproto.AgentView
		var enabled, goalEnabled int
		if err := rows.Scan(&v.Name, &enabled, &v.Group, &v.Image, &goalEnabled, &v.CurrentGoalTaskKey); err != nil {
			return nil, err
		}
		v.Enabled = enabled != 0
		v.GoalEnabled = goalEnabled != 0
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

// withDBAgentSource makes svc read its agent projection from its own
// database, so tests that seed agents rows exercise the snapshot route.
func withDBAgentSource(svc *Service) {
	svc.SetAgentSource(dbAgentSource{db: svc.reader()})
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
	st := storetest.Open(t)
	svc := NewService(st.DB, "customer", nil)
	svc.SetReader(st.Reader())
	seedAgent(t, svc, "reader-agent", "dev-team")
	// A held writer on the single write connection must not block the
	// snapshot route, which reads through the read pool the way the module
	// API's agent projection does.
	svc.SetAgentSource(dbAgentSource{db: st.Reader()})
	tx, err := st.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE agents SET "group" = "group" WHERE name = 'reader-agent'`); err != nil {
		t.Fatal(err)
	}
	snap, err := svc.snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Exists("reader-agent") || snap.Group("reader-agent") != "dev-team" {
		t.Fatalf("snapshot under held writer = exists %v group %q; want reader-agent/dev-team",
			snap.Exists("reader-agent"), snap.Group("reader-agent"))
	}
}
