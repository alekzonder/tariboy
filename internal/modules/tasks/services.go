package tasksmodule

import (
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

func (m *Module) services() []modkit.Service {
	var services []modkit.Service
	if m.cfg.Metrics != nil {
		services = append(services, modkit.ServiceOf(taskproto.MetricsSnapshotService,
			"Read task and workflow data for metrics", m.cfg.Metrics.MetricsSnapshot))
	}
	return services
}
