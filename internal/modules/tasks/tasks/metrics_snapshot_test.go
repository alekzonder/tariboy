package tasks

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskstest"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

const (
	snapshotSince = "2026-12-01T00:00:00.000000000Z"
	snapshotStart = "2026-12-01T01:00:00.000000000Z"
	snapshotUntil = "2026-12-02T00:00:00.000000000Z"
)

func snapshotExec(t *testing.T, svc *Service, query string, args ...any) {
	t.Helper()
	if _, err := svc.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func metricsSnapshotFixture(t *testing.T) *Service {
	t.Helper()
	st := taskstest.Open(t)
	svc := NewService(st.DB, "customer", nil)
	svc.SetReader(st.Reader())
	svc.SetAgentSource(&fakeAgentSource{})
	snapshotExec(t, svc, `INSERT INTO task_queues(prefix, name, created_at, updated_at) VALUES ('DEV', 'Development', ?, ?)`, snapshotSince, snapshotSince)
	snapshotExec(t, svc, `INSERT INTO task_workflow_images(digest, name, version, manifest, built_at)
		VALUES ('v1', 'development', '1.0.0', '{}', ?), ('v2', 'development', '2.0.0', '{}', ?)`, snapshotSince, snapshotSince)
	snapshotExec(t, svc, `INSERT INTO tasks(id, task_key, queue_prefix, title, status, author, customer, workflow_digest, created_at, updated_at, started_at, completed_at)
		VALUES (1, 'DEV-current', 'DEV', 'Current', 'done', 'user:customer', 'user:customer', 'v2', ?, ?, ?, ?),
		(2, 'DEV-other', 'DEV', 'Other', 'in_progress', 'user:customer', 'user:customer', NULL, ?, ?, '', ''),
		(3, 'DEV-until', 'DEV', 'Until', 'done', 'user:customer', 'user:customer', NULL, ?, ?, '', ?),
		(4, 'DEV-active', 'DEV', 'Active', 'open', 'user:customer', 'user:customer', NULL, ?, ?, '', ?),
		(5, 'DEV-tagged', 'DEV', 'Tagged', 'open', 'user:customer', 'user:customer', NULL, ?, ?, '', ''),
		(6, 'DEV-since', 'DEV', 'Since', 'done', 'user:customer', 'user:customer', NULL, ?, ?, '', ?)`,
		snapshotSince, snapshotSince, snapshotStart, snapshotStart, snapshotSince, snapshotSince,
		snapshotSince, snapshotSince, snapshotUntil, snapshotSince, snapshotSince, snapshotStart, snapshotSince, snapshotSince,
		snapshotSince, snapshotSince, snapshotSince)
	// DEV-current is both task 1's current key and task 2's historical alias.
	snapshotExec(t, svc, `INSERT INTO task_key_aliases(old_key, task_id, created_at)
		VALUES ('DEV-old', 1, ?), ('DEV-older', 1, ?), ('DEV-current', 2, ?)`, snapshotSince, snapshotSince, snapshotSince)
	snapshotExec(t, svc, `INSERT INTO task_status_visits(task_id, sequence, status_id, outcome, workflow_digest, entered_at, left_at, rejected_requests, entered_by)
		VALUES (1, 2, 'done', '', 'v2', ?, '', 0, 'agent:dev'),
		(1, 1, 'work', 'ship', 'v1', ?, ?, 3, 'agent:dev')`, snapshotStart, snapshotSince, snapshotStart)
	snapshotExec(t, svc, `INSERT INTO task_events(event_id, task_id, queue_prefix, kind, actor, payload, created_at)
		VALUES ('created', 1, 'DEV', 'task.created', 'user:customer', '{}', ?),
		('invalid', 1, 'DEV', 'task.updated', 'user:customer', 'invalid', ?),
		('number', 1, 'DEV', 'task.updated', 'user:customer', '{"status": 7}', ?),
		('absent', 1, 'DEV', 'task.updated', 'user:customer', '{}', ?),
		('done', 1, 'DEV', 'task.updated', 'user:customer', '{"status":"done"}', ?),
		('imported', 2, 'DEV', 'task.imported', 'user:customer', '{"status":"in_progress"}', ?)`,
		snapshotStart, snapshotSince, snapshotSince, snapshotSince, snapshotSince, snapshotSince)
	snapshotExec(t, svc, `INSERT INTO task_comments(id, task_id, author, body, created_at, updated_at)
		VALUES (1, 1, 'agent:dev', 'question', ?, ?)`, snapshotSince, snapshotSince)
	snapshotExec(t, svc, `INSERT INTO task_waiting_for(task_id, expected_principal, requesting_principal, requesting_comment_id, requested_at, resolved_at)
		VALUES (1, 'user:customer', 'agent:dev', 1, ?, ''),
		(1, 'user:customer', 'agent:dev', 1, ?, ?),
		(1, 'agent:other', 'agent:dev', 1, ?, '')`, snapshotStart, snapshotSince, snapshotStart, snapshotSince)
	return svc
}

func TestMetricsSnapshotExactKeyAndProjection(t *testing.T) {
	t.Parallel()
	svc := metricsSnapshotFixture(t)
	ctx := t.Context()
	mixed := "dev-cUrReNt"
	detail, err := svc.GetTask(ctx, CustomerActor("customer"), mixed)
	if err != nil || detail.Task.Key != "DEV-current" {
		t.Fatalf("fixture GetTask(%q) = %q, %v", mixed, detail.Task.Key, err)
	}
	if _, err := svc.GetTask(ctx, AgentActor("stranger"), "DEV-current"); ErrorCode(err) != "not_found" {
		t.Fatalf("fixture visibility = %v, want not_found", err)
	}
	task := taskproto.MetricsTaskSnapshot{
		ID: 1, Key: "DEV-current", Title: "Current", Status: "done", Customer: "user:customer",
		WorkflowDigest: "v2", StartedAt: snapshotStart, CompletedAt: snapshotStart, CustomerQuestions: 2,
		Aliases: []string{"DEV-old", "DEV-older"},
		Visits: []taskproto.MetricsVisit{
			{Status: "work", Outcome: "ship", WorkflowDigest: "v1", EnteredAt: snapshotSince, LeftAt: snapshotStart, RejectedRequests: 3},
			{Status: "done", WorkflowDigest: "v2", EnteredAt: snapshotStart},
		},
		Changes: []taskproto.MetricsStatusChange{
			{Status: "open", CreatedAt: snapshotStart}, {Status: "done", CreatedAt: snapshotSince},
		},
	}
	workflows := []taskproto.MetricsWorkflowVersion{
		{Name: "development", Version: "1.0.0", Digest: "v1"},
		{Name: "development", Version: "2.0.0", Digest: "v2"},
	}
	for _, req := range []taskproto.MetricsSnapshotRequest{
		{Key: "  DEV-current  "}, {Key: "DEV-old"}, {Key: "DEV-older", TaskKeys: []string{"DEV-other"}},
	} {
		got, err := svc.MetricsSnapshot(ctx, req)
		want := taskproto.MetricsSnapshotResponse{Tasks: []taskproto.MetricsTaskSnapshot{task}, Workflows: workflows}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("snapshot %+v = %#v, %v; want %#v", req, got, err, want)
		}
	}
	got, err := svc.MetricsSnapshot(ctx, taskproto.MetricsSnapshotRequest{Key: mixed})
	if err != nil || got.Tasks == nil || len(got.Tasks) != 0 {
		t.Fatalf("mixed-case snapshot = %#v, %v; want empty tasks array", got, err)
	}
}

func TestMetricsSnapshotReportUsesReader(t *testing.T) {
	t.Parallel()
	svc := metricsSnapshotFixture(t)
	// More than SQLite can bind as individual variables.
	keys := make([]string, 33_000)
	for i := range keys {
		keys[i] = fmt.Sprintf("MISSING-%d", i)
	}
	keys[0], keys[1], keys[2], keys[3] = "DEV-old", "DEV-current", "DEV-tagged", "dev-until"
	keys[4] = " DEV-until "

	writer, err := svc.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(t.Context(), `UPDATE tasks SET title = 'uncommitted' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := svc.MetricsSnapshot(ctx, taskproto.MetricsSnapshotRequest{Since: snapshotSince, Until: snapshotUntil, TaskKeys: keys})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 4 || got.Tasks[0].Key != "DEV-current" || got.Tasks[0].Title != "Current" ||
		got.Tasks[1].Key != "DEV-other" || got.Tasks[2].Key != "DEV-tagged" || got.Tasks[3].Key != "DEV-since" {
		t.Fatalf("report tasks = %#v", got.Tasks)
	}
	other := got.Tasks[1]
	if !reflect.DeepEqual(other.Changes, []taskproto.MetricsStatusChange{{Status: "in_progress", CreatedAt: snapshotSince}}) ||
		other.Aliases == nil || len(other.Aliases) != 0 || other.Visits == nil || other.WorkflowDigest != "" {
		t.Errorf("report alias task = %#v", other)
	}
	tagged := got.Tasks[2]
	if tagged.Aliases == nil || tagged.Visits == nil || tagged.Changes == nil {
		t.Errorf("report empty lists = %#v", tagged)
	}
}

func TestMetricsSnapshotEmptyArrays(t *testing.T) {
	t.Parallel()
	st := taskstest.Open(t)
	svc := NewService(st.DB, "customer", nil)
	svc.SetReader(st.Reader())
	got, err := svc.MetricsSnapshot(t.Context(), taskproto.MetricsSnapshotRequest{Key: "DEV-missing"})
	want := taskproto.MetricsSnapshotResponse{Tasks: []taskproto.MetricsTaskSnapshot{}, Workflows: []taskproto.MetricsWorkflowVersion{}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("empty snapshot = %#v, %v; want %#v", got, err, want)
	}
}
