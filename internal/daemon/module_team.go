package daemon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/groups"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/registry"
)

type moduleTeamCallbacks struct {
	cctx *registry.Ctx
}

func (c moduleTeamCallbacks) TeamSnapshot(ctx context.Context, req modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error) {
	var out modproto.TeamSnapshotResult
	if !agent.ValidName(req.Name) {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_name", Msg: "invalid group name " + req.Name}
	}
	group, ok, err := groups.NewStore(c.cctx.Store, time.Now).Get(req.Name)
	if err != nil {
		return out, storeCallbackError(err)
	}
	if !ok {
		return out, &modproto.ServiceError{Status: http.StatusNotFound, Code: "not_found", Msg: fmt.Sprintf("group %q not found", req.Name)}
	}
	members, err := agent.NewStore(c.cctx.Store).ListByGroup(req.Name)
	if err != nil {
		return out, storeCallbackError(err)
	}
	out.Lead = group.Lead
	out.Members = make([]modproto.TeamMember, 0, len(members))
	for _, a := range members {
		if err := ctx.Err(); err != nil {
			return modproto.TeamSnapshotResult{}, err
		}
		out.Members = append(out.Members, modproto.TeamMember{Enabled: a.Enabled, TeamAgentSpec: modproto.TeamAgentSpec{
			Name: a.Name, Image: a.ImageRef, Cwd: a.Cwd, Harness: a.HarnessType, Model: a.Model, Effort: a.Effort,
			Interactive: a.Interactive, Plugins: append([]string{}, a.Plugins...), TimeoutS: a.TimeoutS,
		}})
	}
	return out, nil
}

func (c moduleTeamCallbacks) hasImage(raw string) bool {
	ref, err := image.ParseRef(raw)
	store := image.Store{Dir: paths.Paths{Base: c.cctx.BaseDir}.ImagesDir()}
	return err == nil && store.Exists(ref)
}

func (c moduleTeamCallbacks) TeamImages(ctx context.Context, req modproto.TeamImagesRequest) (modproto.TeamImagesResult, error) {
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

func (c moduleTeamCallbacks) TeamCreateGroup(ctx context.Context, req modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error) {
	var out modproto.TeamCreateGroupResult
	if !agent.ValidName(req.Name) || req.Lead != "" && !agent.ValidName(req.Lead) {
		return out, &modproto.ServiceError{Status: http.StatusBadRequest, Code: "bad_name", Msg: "invalid group or lead name"}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if _, err := c.cctx.Groups.Create(req.Name, req.Lead); err != nil {
		return out, storeCallbackError(err)
	}
	return modproto.TeamCreateGroupResult{Name: req.Name}, nil
}

func (c moduleTeamCallbacks) TeamRunAgent(ctx context.Context, req modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error) {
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
	existing, err := agent.NewStore(c.cctx.Store).Get(req.Name)
	if err == nil {
		if existing.Group != req.Group || existing.ImageRef != req.Image {
			return modproto.TeamRunAgentResult{Name: req.Name, Status: "failed", Error: "existing agent has different group or image"}, nil
		}
		return modproto.TeamRunAgentResult{Name: req.Name, Status: "reused"}, nil
	}
	if !errors.Is(err, agent.ErrNotFound) {
		return out, storeCallbackError(err)
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	name, err := c.cctx.Control.Run(registry.RunSpec{
		Name: req.Name, ImageRef: req.Image, Group: req.Group, Cwd: req.Cwd,
		Harness: req.Harness, Model: req.Model, Effort: req.Effort, Interactive: req.Interactive,
		Plugins: req.Plugins, TimeoutS: req.TimeoutS,
	})
	if err != nil {
		return out, storeCallbackError(err)
	}
	return modproto.TeamRunAgentResult{Name: name, Status: "created"}, nil
}
