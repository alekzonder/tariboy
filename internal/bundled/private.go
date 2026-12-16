package bundled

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

// SetupCallbacks exposes first-run host facts and actions to Compose.
type SetupCallbacks interface {
	SetupClaim(context.Context) (modproto.SetupClaimResult, error)
	SetupFacts(context.Context) (modproto.SetupFactsResult, error)
	SetupTools(context.Context) (modproto.SetupToolsResult, error)
	SetupCatalog(context.Context, modproto.SetupCatalogRequest) (modproto.SetupCatalogResult, error)
	SetupRegister(context.Context) (modproto.SetupRegisterResult, error)
	SetupBuild(context.Context, modproto.SetupBuildRequest) (modproto.SetupBuildResult, error)
}

// PrivateHandlers binds only the host operations supplied by the daemon.
type PrivateHandlers struct {
	Team  TeamCallbacks
	Setup SetupCallbacks
}

type PrivateOperation struct {
	Path, Operation, Summary, Permission, Owner, Label string
	Request, Result                                    any
	Mutation                                           bool
	Available                                          func(PrivateHandlers) bool
	Bind                                               func(PrivateHandlers) (any, func(context.Context) (any, error))
}

func composeOperation[Req, Res any](path, operation, summary string, mutation bool, available func(PrivateHandlers) bool, call func(context.Context, PrivateHandlers, Req) (Res, error)) PrivateOperation {
	return PrivateOperation{
		Path: path, Operation: operation, Summary: summary, Permission: modproto.PermComposeCallbacks, Owner: "Compose", Label: "Compose callback",
		Request: *new(Req), Result: *new(Res), Mutation: mutation, Available: available,
		Bind: func(h PrivateHandlers) (any, func(context.Context) (any, error)) {
			var req Req
			return &req, func(ctx context.Context) (any, error) { return call(ctx, h, req) }
		},
	}
}

// PrivateOperations pins the request, response and handler together for each route.
func PrivateOperations() []PrivateOperation {
	team := func(h PrivateHandlers) bool { return h.Team != nil }
	setup := func(h PrivateHandlers) bool { return h.Setup != nil }
	return []PrivateOperation{
		composeOperation("compose/team/snapshot", "compose.team.snapshot", "Read the lead and members for a team export", false, team,
			func(ctx context.Context, h PrivateHandlers, req modproto.TeamSnapshotRequest) (modproto.TeamSnapshotResult, error) {
				return h.Team.TeamSnapshot(ctx, req)
			}),
		composeOperation("compose/team/images", "compose.team.images", "Check published image references in request order", false, team,
			func(ctx context.Context, h PrivateHandlers, req modproto.TeamImagesRequest) (modproto.TeamImagesResult, error) {
				return h.Team.TeamImages(ctx, req)
			}),
		composeOperation("compose/team/create-group", "compose.team.createGroup", "Provision a group for team import", true, team,
			func(ctx context.Context, h PrivateHandlers, req modproto.TeamCreateGroupRequest) (modproto.TeamCreateGroupResult, error) {
				return h.Team.TeamCreateGroup(ctx, req)
			}),
		composeOperation("compose/team/run-agent", "compose.team.runAgent", "Run or reuse one agent for team import", true, team,
			func(ctx context.Context, h PrivateHandlers, req modproto.TeamRunAgentRequest) (modproto.TeamRunAgentResult, error) {
				return h.Team.TeamRunAgent(ctx, req)
			}),
		composeOperation("compose/setup/claim", "compose.setup.claim", "Claim automatic setup once per daemon start", true, setup,
			func(ctx context.Context, h PrivateHandlers, req modproto.SetupClaimRequest) (modproto.SetupClaimResult, error) {
				return h.Setup.SetupClaim(ctx)
			}),
		composeOperation("compose/setup/facts", "compose.setup.facts", "Read the default Store marker and published basic tags", false, setup,
			func(ctx context.Context, h PrivateHandlers, req modproto.SetupFactsRequest) (modproto.SetupFactsResult, error) {
				return h.Setup.SetupFacts(ctx)
			}),
		composeOperation("compose/setup/tools", "compose.setup.tools", "Check host setup tools and harnesses", false, setup,
			func(ctx context.Context, h PrivateHandlers, req modproto.SetupToolsRequest) (modproto.SetupToolsResult, error) {
				return h.Setup.SetupTools(ctx)
			}),
		composeOperation("compose/setup/catalog", "compose.setup.catalog", "Read Store registrations for status or setup", false, setup,
			func(ctx context.Context, h PrivateHandlers, req modproto.SetupCatalogRequest) (modproto.SetupCatalogResult, error) {
				return h.Setup.SetupCatalog(ctx, req)
			}),
		composeOperation("compose/setup/register", "compose.setup.register", "Register the default Store unless removed", true, setup,
			func(ctx context.Context, h PrivateHandlers, req modproto.SetupRegisterRequest) (modproto.SetupRegisterResult, error) {
				return h.Setup.SetupRegister(ctx)
			}),
		composeOperation("compose/setup/build", "compose.setup.build", "Build basic from the selected Store", true, setup,
			func(ctx context.Context, h PrivateHandlers, req modproto.SetupBuildRequest) (modproto.SetupBuildResult, error) {
				return h.Setup.SetupBuild(ctx, req)
			}),
	}
}
