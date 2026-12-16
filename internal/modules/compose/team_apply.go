package compose

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	compose "github.com/alekzonder/tariboy/internal/composefile"
	"github.com/alekzonder/tariboy/internal/teamportable"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
	"gopkg.in/yaml.v3"
)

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

// saveImportOperation persists the import operation before the step it records.
// An unsaved state would make resume repeat or skip that step, so a failure
// stops the import.
func saveImportOperation(service teamportable.Service, operation teamportable.Operation, step string) error {
	if err := service.SaveOperation(operation); err != nil {
		return modkit.Error{Code: "import_state_unsaved", Msg: fmt.Sprintf("import %s: could not save operation state at step %q: %v", operation.ImportID, step, err)}
	}
	return nil
}

func (s *state) teamApply(ctx context.Context, p modkit.Params) (any, error) {
	service := s.imports
	preview, err := service.Load(p.String("id"))
	if err != nil {
		return nil, teamError("import_not_found", err)
	}
	operation, err := service.Operation(preview.ImportID)
	if err != nil {
		return nil, teamError("import_not_found", err)
	}
	resolvedRefs, err := resolveTeamImportCompose(p, &preview, operation)
	if err != nil {
		return nil, err
	}
	updateExisting := operation.UpdateExisting
	switch p["update_existing"] {
	case true, "true", "1":
		updateExisting = true
	case false, "false", "0":
		updateExisting = false
	}
	planned, file, planErr := s.planTeamImport(ctx, preview)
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
	defer startImportLeaseHeartbeat(service, preview.ImportID)()
	applied, err := s.applyTeam(ctx, file, &operation)
	if err != nil {
		operation.Status, operation.Error = "failed", err.Error()
		if errors.Is(err, modkit.ErrComposeCallbackUnknown) {
			operation.Error = modkit.ErrComposeCallbackUnknown.Error()
		}
		if saveErr := saveImportOperation(service, operation, "failed"); saveErr != nil {
			return nil, errors.Join(err, saveErr)
		}
		return nil, err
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

func (s *state) applyTeam(ctx context.Context, file compose.File, op *teamportable.Operation) (TeamApplyResult, error) {
	var out TeamApplyResult
	for name, group := range file.Groups {
		_, err := s.core.TeamCreateGroup(ctx, modproto.TeamCreateGroupRequest{Name: name, Lead: group.Lead})
		if err != nil {
			if e, ok := errors.AsType[*modproto.ServiceError](err); ok && e.Code != "module_unavailable" {
				return out, modkit.Error{Code: "create_failed", Msg: e.Msg}
			}
			return out, err
		}
	}
	out = TeamApplyResult{Groups: len(file.Groups), Agents: make([]TeamApplyAgent, 0, len(file.Agents)), Complete: true}
	for name, spec := range file.Agents {
		item, err := s.applyTeamAgent(ctx, name, spec)
		if err != nil {
			return out, err
		}
		if item.Status == "failed" {
			out.Complete = false
		}
		out.Agents = append(out.Agents, item)
		op.Steps = append(op.Steps, teamportable.OperationStep{Kind: "agent", Name: item.Name, Status: item.Status, Error: item.Error})
		if len(out.Agents) < len(file.Agents) {
			if err := saveImportOperation(s.imports, *op, "running"); err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

func (s *state) applyTeamAgent(ctx context.Context, name string, spec compose.AgentSpec) (TeamApplyAgent, error) {
	req := modproto.TeamRunAgentRequest{Group: spec.Group, TeamAgentSpec: modproto.TeamAgentSpec{Name: name, Image: spec.Image, Cwd: spec.Cwd, Capabilities: spec.Capabilities}}
	if h := spec.Harness; h != nil {
		req.Harness, req.Model, req.Effort, req.Interactive = h.Type, h.Model, h.Effort, h.Interactive
	}
	timeout, err := spec.TimeoutSeconds()
	if err != nil {
		return TeamApplyAgent{Name: name, Status: "failed", Error: err.Error()}, nil
	}
	req.TimeoutS = timeout
	result, err := s.core.TeamRunAgent(ctx, req)
	if err != nil {
		// A definite refusal is one failed agent. A lost reply stops the import.
		if e, ok := errors.AsType[*modproto.ServiceError](err); ok && e.Code != "module_unavailable" {
			return TeamApplyAgent{Name: name, Status: "failed", Error: e.Msg}, nil
		}
		return TeamApplyAgent{}, err
	}
	return TeamApplyAgent(result), nil
}

// resolveTeamImportCompose sets the compose YAML of preview from the request,
// or from the saved operation of a resume, with image refs rewritten. It
// returns the refs of the saved operation merged with those of the request.
func resolveTeamImportCompose(p modkit.Params, preview *teamportable.Preview, operation teamportable.Operation) (map[string]string, error) {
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
	refs, _ := p["refs"].(map[string]any)
	for original, value := range refs {
		if replacement, ok := value.(string); ok && replacement != "" {
			resolvedRefs[original] = replacement
		}
	}
	if len(resolvedRefs) > 0 {
		rewritten, err := rewriteTeamComposeRefs(preview.ComposeYAML, resolvedRefs)
		if err != nil {
			return nil, teamError("bad_compose", err)
		}
		preview.ComposeYAML = rewritten
	}
	return resolvedRefs, nil
}

func checkTeamImportConflicts(planned TeamImportPlan, updateExisting bool) error {
	for _, group := range planned.Groups {
		if group.Conflict && !updateExisting {
			return modkit.Error{Code: "team_conflict", Msg: "destination team exists; rename it in YAML or choose update existing"}
		}
	}
	for _, candidate := range planned.Agents {
		if candidate.Conflict {
			return modkit.Error{Code: "agent_conflict", Msg: candidate.Name + ": " + candidate.Message}
		}
	}
	return nil
}

// startImportLeaseHeartbeat keeps the import lease fresh, so a status request
// does not take a long apply for an interrupted one, until the returned
// function stops it.
func startImportLeaseHeartbeat(service teamportable.Service, importID string) (stop func()) {
	heartbeatDone := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := service.TouchLease(importID); err != nil {
					slog.Warn("team import: lease heartbeat failed", "import", importID, "err", err)
				}
			case <-heartbeatDone:
				return
			}
		}
	}()
	return func() { close(heartbeatDone); <-stopped }
}
