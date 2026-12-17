package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/image"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type TeamCallbacks struct {
	Ctx *dispatch.Ctx
}

func (c TeamCallbacks) TeamSnapshot(ctx context.Context, req modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error) {
	var out modproto.TeamSnapshotResult
	if !agent.ValidName(req.Name) {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_name", Msg: "invalid group name " + req.Name}
	}
	snapshot, err := c.Ctx.GroupServices.Snapshot(ctx)
	if err != nil {
		return out, err
	}
	index := slices.IndexFunc(snapshot.Groups, func(g groupproto.Group) bool { return g.Name == req.Name })
	if index < 0 {
		return out, &modproto.ServiceError{Status: http.StatusNotFound, Code: "not_found", Msg: fmt.Sprintf("group %q not found", req.Name)}
	}
	group := snapshot.Groups[index]
	out.Lead = group.Lead
	out.Members = make([]modproto.TeamMember, 0, len(group.Members))
	agents := agentStore(c.Ctx)
	for _, member := range group.Members {
		if err := ctx.Err(); err != nil {
			return modproto.TeamSnapshotResult{}, err
		}
		a, err := agents.ModuleAgent(member.Name)
		if errors.Is(err, agent.ErrNotFound) {
			continue
		}
		if err != nil {
			return modproto.TeamSnapshotResult{}, err
		}
		if a.ModuleView().Incarnation != member.Incarnation {
			continue
		}
		out.Members = append(out.Members, modproto.TeamMember{Enabled: a.Enabled, TeamAgentSpec: modproto.TeamAgentSpec{
			Name: a.Name, Image: a.ImageRef, Cwd: a.Cwd, Harness: a.HarnessType, Model: a.Model, Effort: a.Effort,
			Interactive: a.Interactive, Capabilities: append([]string{}, a.Capabilities...), TimeoutS: a.TimeoutS,
		}})
	}
	return out, nil
}

func (c TeamCallbacks) hasImage(raw string) bool {
	ref, err := image.ParseRef(raw)
	return err == nil && imageStore(c.Ctx).Exists(ref)
}

func (c TeamCallbacks) TeamImages(ctx context.Context, req modproto.TeamImagesRequest) (modproto.TeamImagesResult, error) {
	if len(req.Refs) == 0 || len(req.Refs) > modproto.MaxTeamImageRefs {
		return modproto.TeamImagesResult{}, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_request", Msg: "invalid image reference count"}
	}
	available := make([]bool, len(req.Refs))
	for i, raw := range req.Refs {
		if err := ctx.Err(); err != nil {
			return modproto.TeamImagesResult{}, err
		}
		available[i] = c.hasImage(raw)
	}
	return modproto.TeamImagesResult{Available: available}, nil
}

func (c TeamCallbacks) TeamCreateGroup(ctx context.Context, req modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error) {
	var out modproto.TeamCreateGroupResult
	if !agent.ValidName(req.Name) || req.Lead != "" && !agent.ValidName(req.Lead) {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_name", Msg: "invalid group or lead name"}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if _, err := c.Ctx.GroupServices.Create(ctx, req.Name, req.Lead); err != nil {
		return out, err
	}
	return modproto.TeamCreateGroupResult{Name: req.Name}, nil
}

func (c TeamCallbacks) TeamRunAgent(ctx context.Context, req modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error) {
	var out modproto.TeamRunAgentResult
	if !agent.ValidName(req.Name) || req.Group != "" && !agent.ValidName(req.Group) {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_name", Msg: "invalid agent or group name"}
	}
	if req.TimeoutS < 0 {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_timeout", Msg: "negative timeout"}
	}
	// The preview may be stale. Check the exact tag and agent again on apply.
	if !c.hasImage(req.Image) {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "image_missing", Msg: "import or build image " + req.Image + " first"}
	}
	existing, err := agent.NewStore(c.Ctx.Store).Get(req.Name)
	if err == nil {
		snapshot, err := c.Ctx.GroupServices.Snapshot(ctx)
		if err != nil {
			return out, err
		}
		if groups.Membership(snapshot, existing.Name, existing.ModuleView().Incarnation).Name != req.Group || existing.ImageRef != req.Image {
			return modproto.TeamRunAgentResult{Name: req.Name, Status: "failed", Error: "existing agent has different group or image"}, nil
		}
		return modproto.TeamRunAgentResult{Name: req.Name, Status: "reused"}, nil
	}
	if !errors.Is(err, agent.ErrNotFound) {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	name, err := c.Ctx.Control.Run(dispatch.RunSpec{
		Name: req.Name, ImageRef: req.Image, Group: req.Group, Cwd: req.Cwd,
		Harness: req.Harness, Model: req.Model, Effort: req.Effort, Interactive: req.Interactive,
		Capabilities: req.Capabilities, TimeoutS: req.TimeoutS,
	})
	if service, ok := errors.AsType[*modproto.ServiceError](err); ok && name != "" {
		// Keep the recovery instructions when assignment failed after creation.
		return out, &modproto.ServiceError{Status: service.Status, Code: service.Code, Msg: err.Error(), Data: service.Data}
	}
	if err != nil {
		return out, err
	}
	return modproto.TeamRunAgentResult{Name: name, Status: "created"}, nil
}
