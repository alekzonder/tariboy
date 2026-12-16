package moduleapi

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TeamCallbacks exposes the core operations needed for team export and import.
type TeamCallbacks interface {
	TeamSnapshot(context.Context, modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error)
	TeamImages(context.Context, modproto.TeamImagesRequest) (modproto.TeamImagesResult, error)
	TeamCreateGroup(context.Context, modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error)
	TeamRunAgent(context.Context, modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error)
}

var teamRoutes = []route{
	composeRoute("compose/team/snapshot", "compose.team.snapshot", "Read the lead and members for a team export",
		func(ctx context.Context, cfg *Config, req modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error) {
			return cfg.TeamCallbacks.TeamSnapshot(ctx, req)
		}),
	composeRoute("compose/team/images", "compose.team.images", "Check published image references in request order",
		func(ctx context.Context, cfg *Config, req modproto.TeamImagesRequest) (modproto.TeamImagesResult, error) {
			return cfg.TeamCallbacks.TeamImages(ctx, req)
		}),
	composeRoute("compose/team/create-group", "compose.team.createGroup", "Provision a group for team import",
		func(ctx context.Context, cfg *Config, req modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error) {
			return cfg.TeamCallbacks.TeamCreateGroup(ctx, req)
		}),
	composeRoute("compose/team/run-agent", "compose.team.runAgent", "Run or reuse one agent for team import",
		func(ctx context.Context, cfg *Config, req modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error) {
			return cfg.TeamCallbacks.TeamRunAgent(ctx, req)
		}),
}
