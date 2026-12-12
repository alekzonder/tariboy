package tasksmodule

// The tests of the lease labels; they moved from the loop with the code
// they test in this change.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/tasks"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

type attributionTaskReader struct {
	tasks map[string]tasks.Task
	err   map[string]error
	seen  []tasks.Actor
	reads []string
}

func (*attributionTaskReader) CustomerLogin() string { return "customer" }

func (r *attributionTaskReader) GetTask(_ context.Context, actor tasks.Actor, key string) (tasks.TaskDetail, error) {
	r.seen = append(r.seen, actor)
	r.reads = append(r.reads, actor.Principal+" "+key)
	if err := r.err[key]; err != nil {
		return tasks.TaskDetail{}, err
	}
	task, ok := r.tasks[key]
	if !ok {
		return tasks.TaskDetail{}, errors.New("task not found")
	}
	return tasks.TaskDetail{Task: task}, nil
}

// TestResolveNativeTaskAttributionReadsGoalAsAgentAndAncestorsAsCustomer: the
// goal is read with the agent's rights, its ancestors with the customer's, and
// the root once more as the agent to learn whether the agent may see it.
func TestResolveNativeTaskAttributionReadsGoalAsAgentAndAncestorsAsCustomer(t *testing.T) {
	t.Parallel()
	reader := &attributionTaskReader{tasks: map[string]tasks.Task{
		"SUPER-1": {Key: "SUPER-1"},
		"SUPER-2": {Key: "SUPER-2", ParentKey: "SUPER-1"},
		"SUPER-3": {Key: "SUPER-3", ParentKey: "SUPER-2"},
	}}

	tests := []struct {
		name      string
		key       string
		wantTask  string
		wantEpic  string
		wantReads []string
	}{
		{name: "root", key: "SUPER-1", wantTask: "SUPER-1", wantEpic: "SUPER-1",
			wantReads: []string{"agent:lively-quokka SUPER-1"}},
		{name: "child", key: "SUPER-2", wantTask: "SUPER-2", wantEpic: "SUPER-1",
			wantReads: []string{"agent:lively-quokka SUPER-2", "user:customer SUPER-1", "agent:lively-quokka SUPER-1"}},
		{name: "grandchild", key: "SUPER-3", wantTask: "SUPER-3", wantEpic: "SUPER-1",
			wantReads: []string{"agent:lively-quokka SUPER-3", "user:customer SUPER-2", "user:customer SUPER-1", "agent:lively-quokka SUPER-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader.reads = nil
			got, err := resolveNativeTaskAttribution(context.Background(), reader, "lively-quokka", tt.key)
			if err != nil {
				t.Fatal(err)
			}
			if got.TaskID != tt.wantTask || got.EpicID != tt.wantEpic || !got.EpicVisible || got.Partial != nil {
				t.Fatalf("attribution = %+v, want %q/%q visible", got, tt.wantTask, tt.wantEpic)
			}
			if strings.Join(reader.reads, ",") != strings.Join(tt.wantReads, ",") {
				t.Fatalf("reads = %v, want %v", reader.reads, tt.wantReads)
			}
		})
	}
}

// TestResolveNativeTaskAttributionStopsAtUnreadableAncestor: an ancestor the
// customer cannot read either ends the walk; the last read ancestor becomes the
// root and the cause is kept in Partial, not returned as an error.
func TestResolveNativeTaskAttributionStopsAtUnreadableAncestor(t *testing.T) {
	t.Parallel()
	cause := errors.New("storage down")
	reader := &attributionTaskReader{
		tasks: map[string]tasks.Task{
			"SUPER-2": {Key: "SUPER-2", ParentKey: "SUPER-1"},
			"SUPER-3": {Key: "SUPER-3", ParentKey: "SUPER-2"},
		},
		err: map[string]error{"SUPER-1": cause},
	}
	got, err := resolveNativeTaskAttribution(context.Background(), reader, "worker", "SUPER-3")
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID != "SUPER-3" || got.EpicID != "SUPER-2" || !errors.Is(got.Partial, cause) {
		t.Fatalf("attribution = %+v, want SUPER-3/SUPER-2 with partial %v", got, cause)
	}
}

func TestResolveNativeTaskAttributionPropagatesLookupError(t *testing.T) {
	t.Parallel()
	want := errors.New("native task unavailable")
	reader := &attributionTaskReader{err: map[string]error{"SUPER-9": want}}
	_, err := resolveNativeTaskAttribution(context.Background(), reader, "worker", "SUPER-9")
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestResolveNativeTaskAttributionRejectsParentCycle(t *testing.T) {
	t.Parallel()
	reader := &attributionTaskReader{tasks: map[string]tasks.Task{
		"SUPER-1": {Key: "SUPER-1", ParentKey: "SUPER-2"},
		"SUPER-2": {Key: "SUPER-2", ParentKey: "SUPER-1"},
	}}
	_, err := resolveNativeTaskAttribution(context.Background(), reader, "worker", "SUPER-1")
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("error = %v, want parent cycle error", err)
	}
}

func TestResolveNativeTaskAttributionUsesRealServiceAuthorization(t *testing.T) {
	t.Parallel()
	state := storetest.Open(t)
	service := tasks.NewService(state.DB, "customer", func() time.Time {
		return time.Date(2026, 8, 3, 6, 0, 0, 0, time.UTC)
	})
	service.SetAgentSource(storetest.AgentSource(state.Reader()))
	service.SetMailroom(newCoreMail(t, state, nil)) // a core that listens: no log of the queue addresses
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := service.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "SUPER", Name: "Super"}); err != nil {
		t.Fatal(err)
	}
	root, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "SUPER", Title: "root", Assignee: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{ParentKey: root.Key, Title: "child"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := resolveNativeTaskAttribution(ctx, service, "worker", child.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID != child.Key || got.EpicID != root.Key || !got.EpicVisible {
		t.Fatalf("attribution=%+v, want %q/%q visible", got, child.Key, root.Key)
	}
	if _, err := resolveNativeTaskAttribution(ctx, service, "outsider", child.Key); tasks.ErrorCode(err) != "not_found" {
		t.Fatalf("outsider error=%v code=%q, want not_found", err, tasks.ErrorCode(err))
	}
}

// TestResolveNativeTaskAttributionRefusesAFormerHolderOnly: a workflow
// holder row lets an agent read its former task, never resolve it as a Goal;
// a task the agent reads only as the ancestor of its own work resolves as it
// always did. (The second half of the loop's
// TestSetGoalRefusesATaskReadOnlyAsAFormerHolder, which the module's
// goal_set tests do not keep.)
func TestResolveNativeTaskAttributionRefusesAFormerHolderOnly(t *testing.T) {
	t.Parallel()
	state := storetest.Open(t)
	service := tasks.NewService(state.DB, "customer", func() time.Time {
		return time.Date(2026, 10, 2, 6, 0, 0, 0, time.UTC)
	})
	service.SetAgentSource(storetest.AgentSource(state.Reader()))
	service.SetMailroom(newCoreMail(t, state, nil))
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	if _, err := service.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: "SUPER", Name: "Super"}); err != nil {
		t.Fatal(err)
	}
	root, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "SUPER", Title: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{ParentKey: root.Key, Title: "child", Assignee: "worker"}); err != nil {
		t.Fatal(err)
	}
	former, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "SUPER", Title: "former"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.DB.Exec(`INSERT INTO task_workflow_holders(task_id, pool, agent, dispatched_at) VALUES (?, 'devs', 'worker', 'now')`,
		former.ID); err != nil {
		t.Fatal(err)
	}
	if detail, err := service.GetTask(ctx, tasks.AgentActor("worker"), former.Key); err != nil || detail.Task.Access != "context" ||
		!detail.HolderReadOnly {
		t.Fatalf("former holder read = %q (holder read-only %t), %v", detail.Task.Access, detail.HolderReadOnly, err)
	}
	if detail, err := service.GetTask(ctx, tasks.AgentActor("worker"), root.Key); err != nil || detail.Task.Access != "context" ||
		detail.HolderReadOnly {
		t.Fatalf("ancestor read = %q (holder read-only %t), %v", detail.Task.Access, detail.HolderReadOnly, err)
	}

	if _, err := resolveNativeTaskAttribution(ctx, service, "worker", former.Key); tasks.ErrorCode(err) != "not_found" {
		t.Fatalf("former holder resolve error = %v; want not_found", err)
	}
	got, err := resolveNativeTaskAttribution(ctx, service, "worker", root.Key)
	if err != nil {
		t.Fatalf("ancestor context reader: %v", err)
	}
	if got.TaskID != root.Key || got.EpicID != root.Key || !got.EpicVisible {
		t.Fatalf("attribution = %+v; want %s as its own visible root", got, root.Key)
	}
}

// crossQueueGoal is a task tree whose root and parent live in queue ROOTQ and
// whose leaf, assigned to agent, lives in queue WORKQ: the agent sees only the
// leaf.
type crossQueueGoal struct {
	service            *tasks.Service
	root, parent, leaf tasks.Task
}

func newCrossQueueGoal(t *testing.T, agentName string) crossQueueGoal {
	t.Helper()
	state := storetest.Open(t)
	service := tasks.NewService(state.DB, "customer", func() time.Time {
		return time.Date(2026, 11, 2, 6, 0, 0, 0, time.UTC)
	})
	service.SetAgentSource(storetest.AgentSource(state.Reader()))
	service.SetMailroom(newCoreMail(t, state, nil)) // a core that listens: no log of the queue addresses
	ctx := context.Background()
	customer := tasks.CustomerActor("customer")
	for _, prefix := range []string{"ROOTQ", "WORKQ"} {
		if _, err := service.CreateQueue(ctx, customer, tasks.CreateQueueInput{Prefix: prefix, Name: prefix}); err != nil {
			t.Fatal(err)
		}
	}
	root, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{Queue: "ROOTQ", Title: "project"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{ParentKey: root.Key, Title: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := service.CreateTask(ctx, customer, tasks.CreateTaskInput{ParentKey: parent.Key, Queue: "WORKQ",
		Title: "order", Assignee: agentName})
	if err != nil {
		t.Fatal(err)
	}
	agentActor := tasks.AgentActor(agentName)
	if _, err := service.GetTask(ctx, agentActor, parent.Key); tasks.ErrorCode(err) != "not_found" {
		t.Fatalf("agent reads its parent in another queue: %v", err)
	}
	if _, err := service.GetTask(ctx, agentActor, root.Key); tasks.ErrorCode(err) != "not_found" {
		t.Fatalf("agent reads the root in another queue: %v", err)
	}
	return crossQueueGoal{service: service, root: root, parent: parent, leaf: leaf}
}

func TestResolveNativeTaskAttributionReachesRootBehindHiddenParent(t *testing.T) {
	t.Parallel()
	tree := newCrossQueueGoal(t, "worker")
	got, err := resolveNativeTaskAttribution(context.Background(), tree.service, "worker", tree.leaf.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID != tree.leaf.Key || got.EpicID != tree.root.Key || got.EpicVisible || got.Partial != nil {
		t.Fatalf("attribution=%+v, want %q/%q hidden", got, tree.leaf.Key, tree.root.Key)
	}
	if _, err := resolveNativeTaskAttribution(context.Background(), tree.service, "outsider", tree.leaf.Key); tasks.ErrorCode(err) != "not_found" {
		t.Fatalf("outsider error=%v, want not_found", err)
	}
}

func assertPartialAttributionWarning(t *testing.T, logs, agentName, goal, root, cause string) {
	t.Helper()
	for _, want := range []string{"level=WARN", "agent=" + agentName, "goal=" + goal, "root=" + root, "err=\"" + cause + "\""} {
		if !strings.Contains(logs, want) {
			t.Fatalf("log %q lacks %q", logs, want)
		}
	}
}
