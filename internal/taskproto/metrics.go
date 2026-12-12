package taskproto

import "context"

// MetricsSnapshots reads the Tasks data used to calculate metrics.
type MetricsSnapshots interface {
	MetricsSnapshot(context.Context, MetricsSnapshotRequest) (MetricsSnapshotResponse, error)
}

// MetricsSnapshotRequest selects one exact current or old key, or the tasks
// done in [Since, Until) and those matching any of the report's TaskKeys.
type MetricsSnapshotRequest struct {
	Key      string   `json:"key,omitempty"`
	Since    string   `json:"since,omitempty"`
	Until    string   `json:"until,omitempty"`
	TaskKeys []string `json:"task_keys,omitempty"`
}

type MetricsSnapshotResponse struct {
	Tasks     []MetricsTaskSnapshot    `json:"tasks"`
	Workflows []MetricsWorkflowVersion `json:"workflows"`
}

type MetricsTaskSnapshot struct {
	ID                int64                 `json:"id"`
	Key               string                `json:"key"`
	Title             string                `json:"title"`
	Status            string                `json:"status"`
	Customer          string                `json:"customer"`
	WorkflowDigest    string                `json:"workflow_digest"`
	StartedAt         string                `json:"started_at"`
	CompletedAt       string                `json:"completed_at"`
	Aliases           []string              `json:"aliases"`
	Visits            []MetricsVisit        `json:"visits"`
	Changes           []MetricsStatusChange `json:"changes"`
	CustomerQuestions int64                 `json:"customer_questions"`
}

type MetricsVisit struct {
	Status           string `json:"status"`
	Outcome          string `json:"outcome"`
	WorkflowDigest   string `json:"workflow_digest"`
	EnteredAt        string `json:"entered_at"`
	LeftAt           string `json:"left_at"`
	RejectedRequests int64  `json:"rejected_requests"`
}

type MetricsStatusChange struct {
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

type MetricsWorkflowVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
}
