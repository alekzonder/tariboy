package moduleapi

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// SetupCallbacks exposes first-run host facts and actions to Compose.
type SetupCallbacks interface {
	SetupClaim(context.Context) (modproto.SetupClaimResult, error)
	SetupFacts(context.Context) (modproto.SetupFactsResult, error)
	SetupTools(context.Context) (modproto.SetupToolsResult, error)
	SetupCatalog(context.Context, modproto.SetupCatalogRequest) (modproto.SetupCatalogResult, error)
	SetupRegister(context.Context) (modproto.SetupRegisterResult, error)
	SetupBuild(context.Context, modproto.SetupBuildRequest) (modproto.SetupBuildResult, error)
}

var setupRoutes = []route{
	composeRoute("compose/setup/claim", "compose.setup.claim", "Claim automatic setup once per daemon start",
		func(ctx context.Context, c *Config, req modproto.SetupClaimRequest) (modproto.SetupClaimResult, error) {
			return c.SetupCallbacks.SetupClaim(ctx)
		}),
	composeRoute("compose/setup/facts", "compose.setup.facts", "Read the default Store marker and published basic tags",
		func(ctx context.Context, c *Config, req modproto.SetupFactsRequest) (modproto.SetupFactsResult, error) {
			return c.SetupCallbacks.SetupFacts(ctx)
		}),
	composeRoute("compose/setup/tools", "compose.setup.tools", "Check host setup tools and harnesses",
		func(ctx context.Context, c *Config, req modproto.SetupToolsRequest) (modproto.SetupToolsResult, error) {
			return c.SetupCallbacks.SetupTools(ctx)
		}),
	composeRoute("compose/setup/catalog", "compose.setup.catalog", "Read Store registrations for status or setup",
		func(ctx context.Context, c *Config, req modproto.SetupCatalogRequest) (modproto.SetupCatalogResult, error) {
			return c.SetupCallbacks.SetupCatalog(ctx, req)
		}),
	composeRoute("compose/setup/register", "compose.setup.register", "Register the default Store unless removed",
		func(ctx context.Context, c *Config, req modproto.SetupRegisterRequest) (modproto.SetupRegisterResult, error) {
			return c.SetupCallbacks.SetupRegister(ctx)
		}),
	composeRoute("compose/setup/build", "compose.setup.build", "Build basic from the selected Store",
		func(ctx context.Context, c *Config, req modproto.SetupBuildRequest) (modproto.SetupBuildResult, error) {
			return c.SetupCallbacks.SetupBuild(ctx, req)
		}),
}
