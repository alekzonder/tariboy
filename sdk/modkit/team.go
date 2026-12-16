package modkit

import (
	"context"
	"errors"
	"slices"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func (c *Client) TeamSnapshot(ctx context.Context, name string) (modproto.TeamSnapshotResult, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var out modproto.TeamSnapshotResult
	if err := c.composeCall(ctx, "compose/team/snapshot", modproto.TeamSnapshotRequest{Name: name}, &out); err != nil {
		return modproto.TeamSnapshotResult{}, err
	}
	if out.Members == nil {
		return modproto.TeamSnapshotResult{}, errors.New("missing team members")
	}
	return out, nil
}

// TeamImages reports availability for every requested ref, including duplicates,
// in request order. A failed batch invalidates the whole check.
func (c *Client) TeamImages(ctx context.Context, refs []string) ([]bool, error) {
	available := make([]bool, 0, len(refs))
	for batch := range slices.Chunk(refs, modproto.MaxTeamImageRefs) {
		var out modproto.TeamImagesResult
		read, cancel := context.WithTimeout(ctx, callTimeout)
		err := c.composeCall(read, "compose/team/images", modproto.TeamImagesRequest{Refs: batch}, &out)
		cancel()
		if err != nil {
			return nil, err
		}
		if len(out.Available) != len(batch) {
			return nil, errors.New("invalid team image result count")
		}
		available = append(available, out.Available...)
	}
	return available, nil
}

func (c *Client) TeamCreateGroup(ctx context.Context, req modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error) {
	var out modproto.TeamCreateGroupResult
	if err := c.composeCall(ctx, "compose/team/create-group", req, &out); err != nil {
		return modproto.TeamCreateGroupResult{}, err
	}
	if out.Name == "" || out.Name != req.Name {
		return modproto.TeamCreateGroupResult{}, ErrComposeCallbackUnknown
	}
	return out, nil
}

func (c *Client) TeamRunAgent(ctx context.Context, req modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error) {
	var out modproto.TeamRunAgentResult
	if req.Capabilities == nil {
		req.Capabilities = []string{}
	}
	if err := c.composeCall(ctx, "compose/team/run-agent", req, &out); err != nil {
		return modproto.TeamRunAgentResult{}, err
	}
	if out.Name == "" || out.Name != req.Name ||
		(out.Status != "created" && out.Status != "reused" && out.Status != "failed") ||
		(out.Status == "failed") != (out.Error != "") {
		return modproto.TeamRunAgentResult{}, ErrComposeCallbackUnknown
	}
	return out, nil
}
