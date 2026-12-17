package compose

import (
	"context"
	"os"
	"time"

	compose "github.com/alekzonder/tariboy/internal/composefile"
	"github.com/alekzonder/tariboy/internal/teamportable"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func teamError(code string, err error) error { return modkit.Error{Code: code, Msg: err.Error()} }

// parseTeamCompose parses and validates the compose YAML of a team import. It
// refuses the sections compose up does not apply yet, so an import never
// applies part of a file.
func parseTeamCompose(raw []byte) (compose.File, error) {
	file, err := compose.Parse(raw)
	if err == nil {
		err = file.Validate()
	}
	if err == nil {
		err = file.UnappliedSections()
	}
	if err != nil {
		return compose.File{}, teamError("bad_compose", err)
	}
	return file, nil
}

func (s *state) teamPreviewYAML(ctx context.Context, p modkit.Params) (any, error) {
	raw := []byte(p.String("yaml"))
	file, err := parseTeamCompose(raw)
	if err != nil {
		return nil, err
	}
	if len(file.Groups) != 1 {
		return nil, modkit.Error{Code: "bad_compose", Msg: "team import requires exactly one group"}
	}
	var team string
	for name := range file.Groups {
		team = name
	}
	preview, err := s.imports.PreviewYAML(team, raw)
	if err != nil {
		return nil, teamError("preview_failed", err)
	}
	return s.planPreview(ctx, preview)
}

// Only a newly staged preview is disposable. Replanning an existing ID
// must leave it available if a core read fails.
func (s *state) planPreview(ctx context.Context, preview teamportable.Preview) (TeamImportPlan, error) {
	plan, _, err := s.planTeamImport(ctx, preview)
	if err != nil {
		_ = os.RemoveAll(preview.StagedDir)
	}
	return plan, err
}

func (s *state) teamPlan(ctx context.Context, p modkit.Params) (any, error) {
	preview, err := s.imports.Load(p.String("id"))
	if err != nil {
		return nil, teamError("import_not_found", err)
	}
	plan, _, err := s.planTeamImport(ctx, preview)
	return plan, err
}

func (s *state) teamStatus(_ context.Context, p modkit.Params) (any, error) {
	op, err := s.imports.RecoverOperation(p.String("id"), time.Now(), 5*time.Minute)
	if err != nil {
		return nil, teamError("import_not_found", err)
	}
	return teamImportOperationFrom(op), nil
}

func (s *state) planTeamImport(ctx context.Context, preview teamportable.Preview) (TeamImportPlan, compose.File, error) {
	file, err := parseTeamCompose(preview.ComposeYAML)
	if err != nil {
		return TeamImportPlan{}, file, err
	}
	agents, err := s.core.Agents(ctx)
	if err != nil {
		return TeamImportPlan{}, file, err
	}
	// Reuse also requires confirming an empty membership.
	needsGroups := len(file.Groups) > 0
	known := make(map[string]modproto.AgentView, len(agents))
	for _, a := range agents {
		known[a.Name] = a
		if _, ok := file.Agents[a.Name]; ok {
			needsGroups = true
		}
	}
	var groups []modproto.GroupView
	if needsGroups {
		groups, err = s.core.Groups(ctx)
		if err != nil {
			return TeamImportPlan{}, file, err
		}
	}
	existingGroups := make(map[string]bool, len(groups))
	for _, g := range groups {
		existingGroups[g.Name] = true
	}
	refs := make([]string, 0, len(file.Agents))
	names := make([]string, 0, len(file.Agents))
	for name, spec := range file.Agents {
		names = append(names, name)
		refs = append(refs, spec.Image)
	}
	available, err := s.core.TeamImages(ctx, refs)
	if err != nil {
		return TeamImportPlan{}, file, err
	}
	agentPlans := make([]TeamImportEntryPlan, 0, len(file.Agents))
	for i, name := range names {
		spec := file.Agents[name]
		action, conflict, message := "create", false, ""
		if !available[i] {
			action, conflict, message = "blocked", true, "required image is unavailable; import/build it or edit YAML"
		} else if existing, ok := known[name]; ok {
			if existing.Group == spec.Group && existing.Image == spec.Image {
				action = "reuse"
			} else {
				action, conflict, message = "rename", true, "destination agent has different group or image"
			}
		}
		agentPlans = append(agentPlans, TeamImportEntryPlan{Name: name, Action: action, Conflict: conflict, Message: message})
	}
	groupPlans := make([]TeamImportEntryPlan, 0, len(file.Groups))
	for name := range file.Groups {
		action, conflict, message := "create", false, ""
		if existingGroups[name] {
			action, conflict, message = "choose", true, "destination team exists; rename it in YAML or explicitly update it"
		}
		groupPlans = append(groupPlans, TeamImportEntryPlan{Name: name, Action: action, Conflict: conflict, Message: message})
	}
	return TeamImportPlan{ImportID: preview.ImportID, Team: preview.Team, YAML: string(preview.ComposeYAML), Images: []TeamImportImagePlan{}, Agents: agentPlans, Groups: groupPlans}, file, nil
}
