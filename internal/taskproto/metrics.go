package taskproto

import (
	"context"
	"errors"
)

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

// Decode one record at a time. Pointers distinguish missing or null fields
// from valid empty strings and zero counts without copying the whole snapshot.
func (t *MetricsTaskSnapshot) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID                *int64                `json:"id"`
		Key               *string               `json:"key"`
		Title             *string               `json:"title"`
		Status            *string               `json:"status"`
		Customer          *string               `json:"customer"`
		WorkflowDigest    *string               `json:"workflow_digest"`
		StartedAt         *string               `json:"started_at"`
		CompletedAt       *string               `json:"completed_at"`
		Aliases           []*string             `json:"aliases"`
		Visits            []MetricsVisit        `json:"visits"`
		Changes           []MetricsStatusChange `json:"changes"`
		CustomerQuestions *int64                `json:"customer_questions"`
	}
	if err := decodeRecord(data, &wire); err != nil {
		return err
	}
	if wire.ID == nil || wire.Key == nil || wire.Title == nil || wire.Status == nil ||
		wire.Customer == nil || wire.WorkflowDigest == nil || wire.StartedAt == nil || wire.CompletedAt == nil ||
		wire.Aliases == nil || wire.Visits == nil || wire.Changes == nil || wire.CustomerQuestions == nil {
		return errors.New("metrics task is missing required fields")
	}
	aliases := make([]string, len(wire.Aliases))
	for i, alias := range wire.Aliases {
		if alias == nil {
			return errors.New("metrics task contains a null alias")
		}
		aliases[i] = *alias
	}
	*t = MetricsTaskSnapshot{
		ID: *wire.ID, Key: *wire.Key, Title: *wire.Title, Status: *wire.Status, Customer: *wire.Customer,
		WorkflowDigest: *wire.WorkflowDigest, StartedAt: *wire.StartedAt, CompletedAt: *wire.CompletedAt,
		Aliases: aliases, Visits: wire.Visits, Changes: wire.Changes, CustomerQuestions: *wire.CustomerQuestions,
	}
	return nil
}

func (v *MetricsVisit) UnmarshalJSON(data []byte) error {
	var wire struct {
		Status           *string `json:"status"`
		Outcome          *string `json:"outcome"`
		WorkflowDigest   *string `json:"workflow_digest"`
		EnteredAt        *string `json:"entered_at"`
		LeftAt           *string `json:"left_at"`
		RejectedRequests *int64  `json:"rejected_requests"`
	}
	if err := decodeRecord(data, &wire); err != nil {
		return err
	}
	if wire.Status == nil || wire.Outcome == nil || wire.WorkflowDigest == nil ||
		wire.EnteredAt == nil || wire.LeftAt == nil || wire.RejectedRequests == nil {
		return errors.New("metrics visit is missing required fields")
	}
	*v = MetricsVisit{
		Status: *wire.Status, Outcome: *wire.Outcome, WorkflowDigest: *wire.WorkflowDigest,
		EnteredAt: *wire.EnteredAt, LeftAt: *wire.LeftAt, RejectedRequests: *wire.RejectedRequests,
	}
	return nil
}

func (c *MetricsStatusChange) UnmarshalJSON(data []byte) error {
	var wire struct {
		Status    *string `json:"status"`
		CreatedAt *string `json:"created_at"`
	}
	if err := decodeRecord(data, &wire); err != nil {
		return err
	}
	if wire.Status == nil || wire.CreatedAt == nil {
		return errors.New("metrics status change is missing required fields")
	}
	*c = MetricsStatusChange{Status: *wire.Status, CreatedAt: *wire.CreatedAt}
	return nil
}

func (w *MetricsWorkflowVersion) UnmarshalJSON(data []byte) error {
	var wire struct {
		Name    *string `json:"name"`
		Version *string `json:"version"`
		Digest  *string `json:"digest"`
	}
	if err := decodeRecord(data, &wire); err != nil {
		return err
	}
	if wire.Name == nil || wire.Version == nil || wire.Digest == nil {
		return errors.New("metrics workflow version is missing required fields")
	}
	*w = MetricsWorkflowVersion{Name: *wire.Name, Version: *wire.Version, Digest: *wire.Digest}
	return nil
}
