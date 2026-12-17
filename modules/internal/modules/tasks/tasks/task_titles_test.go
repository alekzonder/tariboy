package tasks

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

func TestTaskTitlesUsesAgentVisibilityAndOriginalKeys(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	snapshotExec(t, svc, `INSERT INTO task_queues(prefix, name, created_at, updated_at)
		VALUES ('DEV', 'Development', '', '')`)
	snapshotExec(t, svc, `INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, assignee, created_at, updated_at)
		VALUES (1, 'DEV-epic', 'DEV', 'Epic', 'open', 'user:customer', 'user:customer', 'agent:dev', '', ''),
		(2, 'DEV-task', 'DEV', 'Task', 'open', 'user:customer', 'user:customer', 'agent:dev', '', ''),
		(3, 'DEV-hidden', 'DEV', 'Hidden', 'open', 'user:customer', 'user:customer', 'agent:other', '', ''),
		(4, 'DEV-empty', 'DEV', '', 'open', 'user:customer', 'user:customer', 'agent:dev', '', ''),
		(5, 'DEV-broken', 'DEV', 'Unreadable', 'open', 'user:customer', 'user:customer', 'agent:dev', '', '')`)
	snapshotExec(t, svc, `UPDATE tasks SET parent_id = 1 WHERE id = 2`)
	snapshotExec(t, svc, `INSERT INTO task_key_aliases(old_key, task_id, created_at) VALUES ('DEV-old', 2, '')`)
	// Corrupt only this task's comments so its GetTask fails after checking visibility.
	snapshotExec(t, svc, `INSERT INTO task_comments(task_id, author, body, revision, created_at, updated_at)
		VALUES (5, 'user:customer', 'comment', 'invalid', '', '')`)

	actor := AgentActor("dev")
	if _, err := svc.GetTask(t.Context(), actor, "DEV-broken"); ErrorStatus(err) != http.StatusInternalServerError || err == nil {
		t.Fatalf("broken task lookup = %v, want internal error", err)
	}
	if detail, err := svc.GetTask(t.Context(), actor, "DEV-empty"); err != nil || detail.Task.Title != "" {
		t.Fatalf("empty title lookup = %q, %v", detail.Task.Title, err)
	}
	source := &fakeAgentSource{}
	svc.SetAgentSource(source)
	keys := slices.Repeat([]string{"DEV-missing"}, 500)
	copy(keys, []string{"DEV-epic", "DEV-broken", "DEV-hidden", "DEV-empty", " dev-OLD ", "DEV-epic"})
	keys[len(keys)-1] = "DEV-task"
	req := taskproto.TaskTitlesRequest{Agent: "dev", Keys: keys}
	got, err := svc.TaskTitles(t.Context(), req)
	want := map[string]string{"DEV-epic": "Epic", " dev-OLD ": "Task", "DEV-task": "Task"}
	if err != nil || !maps.Equal(got.Titles, want) {
		t.Fatalf("titles = %v, %v; want %v", got.Titles, err, want)
	}
	if source.agentsCalls != 1 || source.groupsCalls != 1 {
		t.Errorf("Agents/Groups calls = %d/%d, want 1/1", source.agentsCalls, source.groupsCalls)
	}

	svc.SetAgentSource(nil)
	got, err = svc.TaskTitles(t.Context(), req)
	if err != nil || got.Titles == nil || len(got.Titles) != 0 {
		t.Fatalf("titles without a directory = %v, %v; want empty map", got.Titles, err)
	}
}

func TestTaskTitlesSkipsDirectoryForEmptyAndOversizedBatches(t *testing.T) {
	t.Parallel()
	svc := newTestService(t)
	source := &fakeAgentSource{}
	svc.SetAgentSource(source)
	got, err := svc.TaskTitles(t.Context(), taskproto.TaskTitlesRequest{Agent: "dev"})
	if err != nil || got.Titles == nil || len(got.Titles) != 0 {
		t.Fatalf("empty batch = %v, %v; want empty map", got.Titles, err)
	}
	_, err = svc.TaskTitles(t.Context(), taskproto.TaskTitlesRequest{Agent: "dev", Keys: make([]string, 501)})
	if err == nil || ErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("oversized batch = %v, want bad request", err)
	}
	if source.agentsCalls != 0 || source.groupsCalls != 0 {
		t.Fatalf("Agents/Groups calls = %d/%d, want 0/0", source.agentsCalls, source.groupsCalls)
	}
}
