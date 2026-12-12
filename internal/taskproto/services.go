// Package taskproto defines the neutral contracts of the Tasks module's services.
package taskproto

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// ServiceCallFunc invokes a service of the named module.
type ServiceCallFunc func(context.Context, string, string, any, any) error

// Services calls Tasks services. An empty Module selects the Tasks module.
type Services struct {
	Module string
	Call   ServiceCallFunc
}

func (s Services) call(ctx context.Context, name string, in, out any) error {
	module := s.Module
	if module == "" {
		module = "tasks"
	}
	if s.Call == nil {
		return modproto.ModuleUnavailable(module)
	}
	return s.Call(ctx, module, name, in, out)
}

// MetricsSnapshotService is the service name of a Tasks metrics snapshot.
const MetricsSnapshotService = "metrics.snapshot"

func (s Services) MetricsSnapshot(ctx context.Context, req MetricsSnapshotRequest) (MetricsSnapshotResponse, error) {
	var out MetricsSnapshotResponse
	err := s.call(ctx, MetricsSnapshotService, req, &out)
	return out, err
}

// AssessmentSubjectService is the service name of a Tasks assessment subject.
const AssessmentSubjectService = "assessment.subject"

func (s Services) AssessmentSubject(ctx context.Context, req AssessmentSubjectRequest) (AssessmentSubjectResponse, error) {
	var out AssessmentSubjectResponse
	err := s.call(ctx, AssessmentSubjectService, req, &out)
	return out, err
}

// TaskTitlesService is the service name of a Tasks title lookup.
const TaskTitlesService = "task.titles"

func (s Services) TaskTitles(ctx context.Context, req TaskTitlesRequest) (TaskTitlesResponse, error) {
	var out TaskTitlesResponse
	err := s.call(ctx, TaskTitlesService, req, &out)
	return out, err
}

func decodeRecord(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(out)
}
