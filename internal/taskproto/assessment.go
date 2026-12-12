package taskproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
)

// AssessmentSubjects reads the Tasks data used to validate an assessment.
type AssessmentSubjects interface {
	AssessmentSubject(context.Context, AssessmentSubjectRequest) (AssessmentSubjectResponse, error)
}

// AssessmentSubjectRequest selects an exact current or old task key and the
// optional subject iteration agent, without the agent: prefix.
type AssessmentSubjectRequest struct {
	TaskKey string `json:"task_key"`
	Agent   string `json:"agent,omitempty"`
}

// AssessmentSubjectResponse holds the canonical key and workflow at the time
// the subject was checked. Linked reports whether the requested agent holds
// the task or wrote an event on it.
type AssessmentSubjectResponse struct {
	Found           bool   `json:"found"`
	TaskKey         string `json:"task_key"`
	WorkflowDigest  string `json:"workflow_digest"`
	WorkflowVersion string `json:"workflow_version"`
	Linked          bool   `json:"linked"`
}

// UnmarshalJSON rejects unknown fields and requires all response fields.
func (r *AssessmentSubjectResponse) UnmarshalJSON(data []byte) error {
	var wire struct {
		Found           *bool   `json:"found"`
		TaskKey         *string `json:"task_key"`
		WorkflowDigest  *string `json:"workflow_digest"`
		WorkflowVersion *string `json:"workflow_version"`
		Linked          *bool   `json:"linked"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return err
	}
	if wire.Found == nil || wire.TaskKey == nil || wire.WorkflowDigest == nil || wire.WorkflowVersion == nil || wire.Linked == nil {
		return errors.New("assessment subject response is missing required fields")
	}
	*r = AssessmentSubjectResponse{
		Found: *wire.Found, Linked: *wire.Linked, TaskKey: *wire.TaskKey,
		WorkflowDigest: *wire.WorkflowDigest, WorkflowVersion: *wire.WorkflowVersion,
	}
	return nil
}
