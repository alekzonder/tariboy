package commands

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/api"
	compose "github.com/alekzonder/tariboy/internal/composefile"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/teamportable"
	"gopkg.in/yaml.v3"
)

func nestedMap(value any) map[string]any { result, _ := value.(map[string]any); return result }

func rewriteTeamComposeRefs(input []byte, refs map[string]string) ([]byte, error) {
	file, err := compose.Parse(input)
	if err != nil {
		return nil, err
	}
	for name, spec := range file.Agents {
		if replacement := refs[spec.Image]; replacement != "" {
			spec.Image = replacement
			file.Agents[name] = spec
		}
	}
	return yaml.Marshal(file)
}

func registryError(code string, err error) error { return api.UserError{Code: code, Msg: err.Error()} }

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
		return compose.File{}, registryError("bad_compose", err)
	}
	return file, nil
}

func teamCompose() registry.Command {
	return registry.WithResult[TeamCompose](registry.Command{Path: "team.compose", Summary: "Render a group as tariboy-compose.yaml", Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/groups/{name}/compose"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		name := p.String("name")
		if err := checkGroupName(name); err != nil {
			return nil, err
		}
		gc, err := requireGroups(c)
		if err != nil {
			return nil, err
		}
		view, err := gc.Inspect(name)
		if err != nil {
			return nil, registryError("not_found", err)
		}
		lead, _ := view["lead"].(string)
		agents, err := agent.NewStore(c.Store).ListByGroup(name)
		if err != nil {
			return nil, err
		}
		file := compose.File{Version: 1, Images: map[string]compose.ImageSpec{}, Groups: map[string]compose.GroupSpec{name: {Lead: lead}}, Agents: map[string]compose.AgentSpec{}}
		for _, member := range agents {
			ref, err := image.ParseRef(member.ImageRef)
			if err != nil {
				return nil, err
			}
			file.Images[ref.Name] = compose.ImageSpec{Context: "./images/" + ref.Name}
			enabled := member.Enabled
			timeout := ""
			if member.TimeoutS > 0 {
				timeout = (time.Duration(member.TimeoutS) * time.Second).String()
			}
			file.Agents[member.Name] = compose.AgentSpec{Image: member.ImageRef, Group: name, Cwd: member.Cwd, Harness: &compose.HarnessSpec{Type: member.HarnessType, Model: member.Model, Effort: member.Effort, Interactive: member.Interactive}, Plugins: append([]string(nil), member.Plugins...), Loop: &compose.LoopSpec{Enabled: &enabled}, Timeout: timeout}
		}
		raw, err := yaml.Marshal(file)
		if err != nil {
			return nil, err
		}
		return TeamCompose{Name: name, YAML: string(raw)}, nil
	}})
}

func teamApplyYAML() registry.Command {
	return registry.Command{Path: "team.import.yaml.apply-internal", Summary: "Apply validated team compose YAML", Args: []registry.Arg{{Name: "yaml", Type: registry.String, Required: true}}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		file, err := parseTeamCompose([]byte(p.String("yaml")))
		if err != nil {
			return nil, err
		}
		for _, spec := range file.Agents {
			ref, err := image.ParseRef(spec.Image)
			if err != nil || !imageStore(c).Exists(ref) {
				return nil, api.UserError{Code: "image_missing", Msg: "import or build image " + spec.Image + " first"}
			}
		}
		gc, err := requireGroups(c)
		if err != nil {
			return nil, err
		}
		for name, group := range file.Groups {
			if _, err := gc.Create(name, group.Lead); err != nil {
				return nil, registryError("create_failed", err)
			}
		}
		results := make([]TeamApplyAgent, 0, len(file.Agents))
		for name, spec := range file.Agents {
			if existing, getErr := agent.NewStore(c.Store).Get(name); getErr == nil {
				if existing.Group != spec.Group || existing.ImageRef != spec.Image {
					results = append(results, TeamApplyAgent{Name: name, Status: "failed", Error: "existing agent has different group or image"})
				} else {
					results = append(results, TeamApplyAgent{Name: name, Status: "reused"})
				}
				continue
			}
			harness, model, effort, interactive := "", "", "", false
			if spec.Harness != nil {
				harness, model, effort, interactive = spec.Harness.Type, spec.Harness.Model, spec.Harness.Effort, spec.Harness.Interactive
			}
			timeoutS, timeoutErr := spec.TimeoutSeconds()
			created, runErr := "", timeoutErr
			if runErr == nil {
				created, runErr = c.Control.Run(registry.RunSpec{ImageRef: spec.Image, Name: name, Cwd: spec.Cwd, Harness: harness, Model: model, Effort: effort, Interactive: interactive, Plugins: spec.Plugins, TimeoutS: timeoutS, Group: spec.Group})
			}
			item := TeamApplyAgent{Name: created, Status: "created"}
			if runErr != nil {
				item = TeamApplyAgent{Name: name, Status: "failed", Error: runErr.Error()}
			}
			results = append(results, item)
		}
		complete := true
		for _, item := range results {
			if item.Status == "failed" {
				complete = false
			}
		}
		return TeamApplyResult{Groups: len(file.Groups), Agents: results, Complete: complete}, nil
	}}
}

func teamImportYAML() registry.Command {
	return registry.WithResult[TeamImportPlan](registry.Command{Path: "team.import.yaml", Summary: "Preview pasted tariboy-compose.yaml", Args: []registry.Arg{{Name: "yaml", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/team-imports/preview-yaml"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		raw := []byte(p.String("yaml"))
		file, err := parseTeamCompose(raw)
		if err != nil {
			return nil, err
		}
		if len(file.Groups) != 1 {
			return nil, api.UserError{Code: "bad_compose", Msg: "team import requires exactly one group"}
		}
		team := ""
		for name := range file.Groups {
			team = name
		}
		service := teamportable.Service{StagingRoot: filepath.Join(c.BaseDir, "team-imports")}
		preview, err := service.PreviewYAML(team, raw)
		if err != nil {
			return nil, registryError("preview_failed", err)
		}
		return planTeamImport(c, preview)
	}})
}

func planTeamImport(c *registry.Ctx, preview teamportable.Preview) (TeamImportPlan, error) {
	file, err := parseTeamCompose(preview.ComposeYAML)
	if err != nil {
		return TeamImportPlan{}, err
	}
	agentPlans := make([]TeamImportEntryPlan, 0, len(file.Agents))
	for name, spec := range file.Agents {
		action, conflict, message := "create", false, ""
		parsedRef, refErr := image.ParseRef(spec.Image)
		if refErr != nil || !imageStore(c).Exists(parsedRef) {
			action, conflict, message = "blocked", true, "required image is unavailable; import/build it or edit YAML"
		} else if existing, getErr := agent.NewStore(c.Store).Get(name); getErr == nil {
			if existing.Group == spec.Group && existing.ImageRef == spec.Image {
				action = "reuse"
			} else {
				action, conflict, message = "rename", true, "destination agent has different group or image"
			}
		}
		agentPlans = append(agentPlans, TeamImportEntryPlan{Name: name, Action: action, Conflict: conflict, Message: message})
	}
	groupPlans := make([]TeamImportEntryPlan, 0, len(file.Groups))
	gc, groupErr := requireGroups(c)
	if groupErr != nil {
		return TeamImportPlan{}, groupErr
	}
	for name := range file.Groups {
		action, conflict, message := "create", false, ""
		if _, inspectErr := gc.Inspect(name); inspectErr == nil {
			action, conflict, message = "choose", true, "destination team exists; rename it in YAML or explicitly update it"
		}
		groupPlans = append(groupPlans, TeamImportEntryPlan{Name: name, Action: action, Conflict: conflict, Message: message})
	}
	return TeamImportPlan{ImportID: preview.ImportID, Team: preview.Team, YAML: string(preview.ComposeYAML), Images: []TeamImportImagePlan{}, Agents: agentPlans, Groups: groupPlans}, nil
}

func teamImportArchivePlan() registry.Command {
	return registry.Command{Path: "team.import.archive.plan", Summary: "Validate and plan a staged portable team import", Args: []registry.Arg{{Name: "id", Type: registry.String, Required: true}}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		service := teamportable.Service{StagingRoot: filepath.Join(c.BaseDir, "team-imports")}
		preview, err := service.Load(p.String("id"))
		if err != nil {
			return nil, registryError("import_not_found", err)
		}
		return planTeamImport(c, preview)
	}}
}

// saveImportOperation persists the import operation before the step it records.
// An unsaved state would make resume repeat or skip that step, so a failure
// stops the import.
func saveImportOperation(service teamportable.Service, operation teamportable.Operation, step string) error {
	if err := service.SaveOperation(operation); err != nil {
		return api.UserError{Code: "import_state_unsaved", Msg: fmt.Sprintf("import %s: could not save operation state at step %q: %v", operation.ImportID, step, err)}
	}
	return nil
}

func teamImportArchiveApply() registry.Command {
	return registry.WithResult[TeamImportApplyResult](registry.Command{Path: "team.import.archive.apply", Summary: "Build images and create a staged portable team", Args: []registry.Arg{{Name: "id", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/team-imports/{id}/apply"}, Handler: teamImportArchiveApplyHandler})
}

func teamImportArchiveApplyHandler(c *registry.Ctx, p registry.Request) (any, error) {
	service := teamportable.Service{StagingRoot: filepath.Join(c.BaseDir, "team-imports")}
	preview, err := service.Load(p.String("id"))
	if err != nil {
		return nil, registryError("import_not_found", err)
	}
	operation, err := service.Operation(preview.ImportID)
	if err != nil {
		return nil, registryError("import_not_found", err)
	}
	resolvedRefs, err := resolveTeamImportCompose(p, &preview, operation)
	if err != nil {
		return nil, err
	}
	updateExisting := operation.UpdateExisting
	if value, ok := p.OptBool("update_existing"); ok {
		updateExisting = value
	}
	planned, planErr := planTeamImport(c, preview)
	if planErr != nil {
		return nil, planErr
	}
	if err := checkTeamImportConflicts(planned, updateExisting); err != nil {
		return nil, err
	}
	operation.ComposeYAML = string(preview.ComposeYAML)
	operation.ResolvedRefs = resolvedRefs
	operation.UpdateExisting = updateExisting
	operation.Status, operation.Error = "running", ""
	if err := saveImportOperation(service, operation, "running"); err != nil {
		return nil, err
	}
	if err := service.TouchLease(preview.ImportID); err != nil {
		return nil, err
	}
	defer service.RemoveLease(preview.ImportID)
	defer startImportLeaseHeartbeat(service, preview.ImportID, c.Log)()
	result, err := registry.Call(c, p.Ctx, teamApplyYAML(), map[string]any{"yaml": string(preview.ComposeYAML)})
	if err != nil {
		operation.Status, operation.Error = "failed", err.Error()
		if saveErr := saveImportOperation(service, operation, "failed"); saveErr != nil {
			return nil, errors.Join(err, saveErr)
		}
		return nil, err
	}
	applied, ok := result.(TeamApplyResult)
	if !ok {
		return nil, fmt.Errorf("team import %s: unexpected apply result %T", preview.ImportID, result)
	}
	for _, item := range applied.Agents {
		operation.Steps = append(operation.Steps, teamportable.OperationStep{Kind: "agent", Name: item.Name, Status: item.Status, Error: item.Error})
	}
	if applied.Complete {
		operation.Status = "complete"
	} else {
		operation.Status = "failed"
	}
	if err := saveImportOperation(service, operation, operation.Status); err != nil {
		return nil, err
	}
	return TeamImportApplyResult{TeamApplyResult: applied, ImportID: preview.ImportID, Operation: teamImportOperationFrom(operation)}, nil
}

// resolveTeamImportCompose sets the compose YAML of preview from the request,
// or from the saved operation of a resume, with image refs rewritten. It
// returns the refs of the saved operation merged with those of the request.
func resolveTeamImportCompose(p registry.Request, preview *teamportable.Preview, operation teamportable.Operation) (map[string]string, error) {
	editedYAML := p.String("yaml")
	if editedYAML == "" {
		editedYAML = operation.ComposeYAML
	}
	if editedYAML != "" {
		if _, err := parseTeamCompose([]byte(editedYAML)); err != nil {
			return nil, err
		}
		preview.ComposeYAML = []byte(editedYAML)
	}
	resolvedRefs := map[string]string{}
	for original, replacement := range operation.ResolvedRefs {
		resolvedRefs[original] = replacement
	}
	for original, value := range nestedMap(p.Params["refs"]) {
		if replacement, ok := value.(string); ok && replacement != "" {
			resolvedRefs[original] = replacement
		}
	}
	if len(resolvedRefs) > 0 {
		rewritten, err := rewriteTeamComposeRefs(preview.ComposeYAML, resolvedRefs)
		if err != nil {
			return nil, registryError("bad_compose", err)
		}
		preview.ComposeYAML = rewritten
	}
	return resolvedRefs, nil
}

func checkTeamImportConflicts(planned TeamImportPlan, updateExisting bool) error {
	for _, group := range planned.Groups {
		if group.Conflict && !updateExisting {
			return api.UserError{Code: "team_conflict", Msg: "destination team exists; rename it in YAML or choose update existing"}
		}
	}
	for _, candidate := range planned.Agents {
		if candidate.Conflict {
			return api.UserError{Code: "agent_conflict", Msg: candidate.Name + ": " + candidate.Message}
		}
	}
	return nil
}

// startImportLeaseHeartbeat keeps the import lease fresh, so a status request
// does not take a long apply for an interrupted one, until the returned
// function stops it.
func startImportLeaseHeartbeat(service teamportable.Service, importID string, log *slog.Logger) (stop func()) {
	heartbeatLog := log
	if heartbeatLog == nil {
		heartbeatLog = slog.Default()
	}
	heartbeatDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := service.TouchLease(importID); err != nil {
					heartbeatLog.Warn("team import: lease heartbeat failed", "import", importID, "err", err)
				}
			case <-heartbeatDone:
				return
			}
		}
	}()
	return func() { close(heartbeatDone) }
}

func teamImportArchiveStatus() registry.Command {
	return registry.WithResult[TeamImportOperation](registry.Command{Path: "team.import.archive.status", Summary: "Inspect portable team import progress", Args: []registry.Arg{{Name: "id", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/team-imports/{id}"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		service := teamportable.Service{StagingRoot: filepath.Join(c.BaseDir, "team-imports")}
		operation, err := service.RecoverOperation(p.String("id"), time.Now(), 5*time.Minute)
		if err != nil {
			return nil, registryError("import_not_found", err)
		}
		return teamImportOperationFrom(operation), nil
	}})
}
