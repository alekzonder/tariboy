package compose

import (
	"context"
	"errors"
	"net/http"
	"time"

	compose "github.com/alekzonder/tariboy/internal/composefile"
	"github.com/alekzonder/tariboy/internal/imageref"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"gopkg.in/yaml.v3"
)

func (m *Module) teamCommands() []modkit.Command {
	return []modkit.Command{
		modkit.WithResult[TeamCompose](modkit.Command{
			Command: modproto.Command{Path: "team.compose", Summary: "Render a group as tariboy-compose.yaml",
				Args: []modproto.Arg{{Name: "name", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/groups/{name}/compose"}},
			Handler: m.command((*state).teamCompose),
		}),
		modkit.WithResult[TeamImportPlan](modkit.Command{
			Command: modproto.Command{Path: "team.import.yaml", Summary: "Preview pasted tariboy-compose.yaml",
				Args: []modproto.Arg{{Name: "yaml", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/team-imports/preview-yaml"}},
			Handler: m.command((*state).teamPreviewYAML),
		}),
		modkit.WithResult[TeamImportApplyResult](modkit.Command{
			Command: modproto.Command{Path: "team.import.archive.apply", Summary: "Build images and create a staged portable team",
				Args: []modproto.Arg{{Name: "id", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/team-imports/{id}/apply"}},
			Handler: m.command((*state).teamApply),
		}),
		modkit.WithResult[TeamImportOperation](modkit.Command{
			Command: modproto.Command{Path: "team.import.archive.status", Summary: "Inspect portable team import progress",
				Args: []modproto.Arg{{Name: "id", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/team-imports/{id}"}},
			Handler: m.command((*state).teamStatus),
		}),
		modkit.WithResult[TeamImportPlan](modkit.Command{
			Command: modproto.Command{Path: "team.import.archive.plan", Summary: "Validate and plan a staged portable team import",
				Args: []modproto.Arg{{Name: "id", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/team-imports/{id}/plan"}},
			Handler: m.command((*state).teamPlan),
		}),
	}
}

func (s *state) teamCompose(ctx context.Context, p modkit.Params) (any, error) {
	return s.renderTeam(ctx, p.String("name"))
}

func (s *state) renderTeam(ctx context.Context, name string) (TeamCompose, error) {
	snapshot, err := s.core.TeamSnapshot(ctx, name)
	if err != nil {
		// The operator command historically returns 400 for an unknown group.
		if e, ok := errors.AsType[*modproto.ServiceError](err); ok && e.Code == "not_found" {
			return TeamCompose{}, modkit.Error{Code: e.Code, Msg: e.Msg}
		}
		return TeamCompose{}, err
	}
	file := compose.File{
		Version: 1, Images: map[string]compose.ImageSpec{},
		Groups: map[string]compose.GroupSpec{name: {Lead: snapshot.Lead}},
		Agents: map[string]compose.AgentSpec{},
	}
	for _, member := range snapshot.Members {
		ref, err := imageref.ParseRef(member.Image)
		if err != nil {
			return TeamCompose{}, err
		}
		file.Images[ref.Name] = compose.ImageSpec{Context: "./images/" + ref.Name}
		enabled := member.Enabled
		timeout := ""
		if member.TimeoutS > 0 {
			timeout = (time.Duration(member.TimeoutS) * time.Second).String()
		}
		file.Agents[member.Name] = compose.AgentSpec{
			Image: member.Image, Group: name, Cwd: member.Cwd,
			Harness:      &compose.HarnessSpec{Type: member.Harness, Model: member.Model, Effort: member.Effort, Interactive: member.Interactive},
			Capabilities: append([]string(nil), member.Capabilities...), Loop: &compose.LoopSpec{Enabled: &enabled}, Timeout: timeout,
		}
	}
	raw, err := yaml.Marshal(file)
	if err != nil {
		return TeamCompose{}, err
	}
	return TeamCompose{Name: name, YAML: string(raw)}, nil
}
