package tasksmodule

import (
	"context"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

func (m *Module) services() []modkit.Service {
	var services []modkit.Service
	if m.cfg.Metrics != nil {
		services = append(services, modkit.ServiceOf(taskproto.MetricsSnapshotService,
			"Read task and workflow data for metrics", m.cfg.Metrics.MetricsSnapshot))
	}
	if m.cfg.Assessment != nil {
		services = append(services, modkit.ServiceOf(taskproto.AssessmentSubjectService,
			"Read a task subject for an assessment", m.cfg.Assessment.AssessmentSubject))
	}
	if m.cfg.Titles != nil {
		services = append(services, modkit.ServiceOf(taskproto.TaskTitlesService,
			"Resolve task titles visible to an agent",
			func(ctx context.Context, req taskproto.TaskTitlesRequest) (taskproto.TaskTitlesResponse, error) {
				out, err := m.cfg.Titles.TaskTitles(ctx, req)
				return out, m.answer(taskproto.TaskTitlesService, err)
			}))
	}
	return services
}

func (p *Process) startupService() modkit.Service {
	return modkit.ServiceOf(taskproto.StartupStatusService, "Read the current registration attempt and service readiness", p.status)
}
