package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

func TestAssessmentSubjectExactKeysAndLinks(t *testing.T) {
	t.Parallel()
	svc := metricsSnapshotFixture(t)
	snapshotExec(t, svc, `UPDATE tasks SET assignee = 'agent:dev' WHERE id = 1`)
	snapshotExec(t, svc, `INSERT INTO task_events(event_id, task_id, queue_prefix, kind, actor, created_at)
		VALUES ('assessment-comment', 1, 'DEV', 'comment', 'agent:former', ?)`, snapshotSince)

	if _, err := svc.GetTask(t.Context(), AgentActor("stranger"), "DEV-current"); ErrorCode(err) != "not_found" {
		t.Fatalf("fixture visibility = %v, want not_found", err)
	}

	for _, tc := range []struct {
		name, key, agent string
		found, linked    bool
	}{
		{name: "current shadows alias and is trimmed", key: " DEV-current ", agent: "dev", found: true, linked: true},
		{name: "historical alias", key: "DEV-old", agent: "dev", found: true, linked: true},
		{name: "event by former assignee", key: "DEV-current", agent: "former", found: true, linked: true},
		{name: "invisible and unlinked", key: "DEV-current", agent: "stranger", found: true},
		{name: "task only", key: "DEV-current", found: true},
		{name: "mixed-case miss", key: "Dev-current", agent: "dev"},
		{name: "missing", key: "DEV-missing", agent: "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := svc.AssessmentSubject(t.Context(), taskproto.AssessmentSubjectRequest{TaskKey: tc.key, Agent: tc.agent})
			want := taskproto.AssessmentSubjectResponse{Found: tc.found, Linked: tc.linked}
			if tc.found {
				want.TaskKey, want.WorkflowDigest, want.WorkflowVersion = "DEV-current", "v2", "2.0.0"
			}
			if err != nil || got != want {
				t.Fatalf("subject = %+v, %v; want %+v", got, err, want)
			}
		})
	}
}

func TestAssessmentSubjectDoesNotUseWriter(t *testing.T) {
	t.Parallel()
	svc := metricsSnapshotFixture(t)
	writer, err := svc.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(t.Context(), `UPDATE tasks SET workflow_digest = 'v1' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got, err := svc.AssessmentSubject(ctx, taskproto.AssessmentSubjectRequest{TaskKey: "DEV-current"})
	if err != nil || !got.Found || got.WorkflowDigest != "v2" || got.WorkflowVersion != "2.0.0" {
		t.Fatalf("subject with writer busy = %+v, %v", got, err)
	}
}
