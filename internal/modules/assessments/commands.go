package assessments

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
	"github.com/alekzonder/tariboy/internal/modules/assessments/metrics"
)

// The gateway binds the declared arguments before forwarding the command.
func (m *Module) commands() []modkit.Command {
	return []modkit.Command{
		modkit.WithResult[assessment.AssessmentList](modkit.Command{
			Command: modproto.Command{
				Path: "assessment.ls", Summary: "List the latest assessment of each iteration and task, newest first", CLIHidden: true,
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/assessments"},
				Args: []modproto.Arg{
					{Name: "iteration", Flag: "iteration", Type: modproto.ArgString, Help: "assessed iteration id"},
					{Name: "task", Flag: "task", Type: modproto.ArgString, Help: "assessed task key"},
					{Name: "agent", Flag: "agent", Type: modproto.ArgString, Help: "assessed agent"},
					{Name: "assessor", Flag: "assessor", Type: modproto.ArgString, Help: "assessor agent"},
					{Name: "image", Flag: "image", Type: modproto.ArgString, Help: "image reference of the assessed iteration"},
					{Name: "image_version", Flag: "image-version", Type: modproto.ArgString, Help: "image version of the assessed iteration"},
					{Name: "limit", Flag: "limit", Type: modproto.ArgInt, Help: "most assessments to return (default 100, at most 1000)"},
					{Name: "history", Flag: "history", Type: modproto.ArgBool,
						Help: "return every assessment, also the ones a later assessment of the same iteration or task replaced"},
				},
			},
			Handler: m.list,
		}),
		modkit.WithResult[assessment.AssessmentShowResult](modkit.Command{
			Command: modproto.Command{
				Path: "assessment.show", Summary: "Show one assessment with its axes and violations", CLIHidden: true,
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/assessments/{id}"},
				Args: []modproto.Arg{{Name: "id", Type: modproto.ArgString, Required: true, Help: "assessment id"}},
			},
			Handler: m.show,
		}),
		modkit.WithResult[metrics.TaskMetrics](modkit.Command{
			Command: modproto.Command{
				Path:    "metrics.task",
				Summary: "Metrics of one task: lead time, status time, usage, rework, questions, quality, agents and versions",
				Args:    []modproto.Arg{{Name: "key", Type: modproto.ArgString, Required: true, Help: "task key, current or old"}},
				HTTP:    &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/metrics/tasks/{key}"},
			},
			Handler: m.task,
		}),
		modkit.WithResult[metrics.MetricsReport](modkit.Command{
			Command: modproto.Command{
				Path:    "metrics.server",
				Summary: "Server metrics over a period, in total and by agent, image version and workflow version",
				Args: []modproto.Arg{
					{Name: "agent", Flag: "agent", Short: "a", Type: modproto.ArgString, Help: "only this agent's iterations and tasks"},
					{Name: "image", Flag: "image", Short: "i", Type: modproto.ArgString, Help: "only iterations and tasks on image NAME[:VERSION]"},
					{Name: "workflow", Flag: "workflow", Short: "w", Type: modproto.ArgString, Help: "only iterations and tasks under workflow NAME[:VERSION]; none for no workflow"},
					{Name: "since", Flag: "since", Short: "s", Type: modproto.ArgString, Help: "RFC 3339 time (inclusive lower bound; default 30 days before until)"},
					{Name: "until", Flag: "until", Short: "u", Type: modproto.ArgString, Help: "RFC 3339 time (exclusive upper bound; default now)"},
				},
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/metrics"},
			},
			Handler: m.report,
		}),
	}
}

func trimmed(r modkit.Request, key string) string {
	value, _, _ := r.OptString(key)
	return strings.TrimSpace(value)
}

func (m *Module) list(_ context.Context, r modkit.Request) (any, error) {
	limit, _, err := r.OptInt("limit")
	if err != nil {
		// The gateway already bound an integer. The SDK also rejects
		// values outside the exact JSON number range, all beyond our limit.
		return nil, modkit.Error{Code: "invalid_assessment", Msg: "limit must be from 1 to 1000"}
	}
	history, _ := r.Params["history"].(bool)
	return m.with(func(s *state) (any, error) {
		return s.assessments.List(assessment.AssessmentFilter{
			Iteration: trimmed(r, "iteration"), Task: trimmed(r, "task"),
			Agent: trimmed(r, "agent"), Assessor: trimmed(r, "assessor"), Image: trimmed(r, "image"),
			ImageVersion: trimmed(r, "image_version"), Limit: limit, History: history,
		})
	})
}

func (m *Module) show(_ context.Context, r modkit.Request) (any, error) {
	id, err := r.String("id")
	if err != nil {
		return nil, err
	}
	return m.with(func(s *state) (any, error) { return s.assessments.Get(strings.TrimSpace(id)) })
}

func (m *Module) task(ctx context.Context, r modkit.Request) (any, error) {
	key, err := r.String("key")
	if err != nil {
		return nil, err
	}
	return m.with(func(s *state) (any, error) { return s.metrics.Task(ctx, strings.TrimSpace(key)) })
}

func (m *Module) report(ctx context.Context, r modkit.Request) (any, error) {
	return m.with(func(s *state) (any, error) {
		var f metrics.Filter
		var err error
		if f.Since, err = bound(r, "since"); err != nil {
			return nil, err
		}
		if f.Until, err = bound(r, "until"); err != nil {
			return nil, err
		}
		f.Agent = trimmed(r, "agent")
		if f.Image, f.ImageVersion, err = metrics.ParseNameVersion(trimmed(r, "image")); err != nil {
			return nil, err
		}
		if f.Workflow, f.WorkflowVersion, err = metrics.ParseNameVersion(trimmed(r, "workflow")); err != nil {
			return nil, err
		}
		return s.metrics.Report(ctx, f)
	})
}

func bound(r modkit.Request, name string) (time.Time, error) {
	value, ok, err := r.OptString(name)
	if !ok {
		return time.Time{}, err
	}
	t, err := modkit.ParseInputTime(value)
	if err != nil {
		return time.Time{}, modkit.Error{Code: "bad_time", Msg: "since and until must be RFC 3339 times"}
	}
	return t, nil
}
