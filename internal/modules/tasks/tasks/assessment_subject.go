package tasks

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

// AssessmentSubject reads the exact task, workflow version and agent link
// from one snapshot.
func (s *Service) AssessmentSubject(ctx context.Context, req taskproto.AssessmentSubjectRequest) (taskproto.AssessmentSubjectResponse, error) {
	tx, err := s.reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return taskproto.AssessmentSubjectResponse{}, err
	}
	defer tx.Rollback() //nolint:errcheck // read-only

	var out taskproto.AssessmentSubjectResponse
	key, principal := strings.TrimSpace(req.TaskKey), "agent:"+req.Agent
	err = tx.QueryRowContext(ctx, `SELECT t.task_key, COALESCE(t.workflow_digest, ''), COALESCE(wi.version, ''),
		(? <> '' AND (t.assignee = ? OR EXISTS(SELECT 1 FROM task_events WHERE task_id = t.id AND actor = ?)))
		FROM tasks t LEFT JOIN task_workflow_images wi ON wi.digest = t.workflow_digest
		WHERE t.id = COALESCE(
			(SELECT id FROM tasks WHERE task_key = ?),
			(SELECT task_id FROM task_key_aliases WHERE old_key = ?)
		)`, req.Agent, principal, principal, key, key).
		Scan(&out.TaskKey, &out.WorkflowDigest, &out.WorkflowVersion, &out.Linked)
	if errors.Is(err, sql.ErrNoRows) {
		return taskproto.AssessmentSubjectResponse{}, nil
	}
	if err != nil {
		return taskproto.AssessmentSubjectResponse{}, err
	}
	out.Found = true
	return out, nil
}
