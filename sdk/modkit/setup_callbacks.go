package modkit

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// SetupClaim claims automatic setup once per daemon start.
func (c *Client) SetupClaim(ctx context.Context) (modproto.SetupClaimResult, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	var result modproto.SetupClaimResult
	err := c.composeCall(ctx, "compose/setup/claim", modproto.SetupClaimRequest{}, &result)
	return result, err
}

// SetupFacts reads the default Store marker and published basic tags.
func (c *Client) SetupFacts(ctx context.Context) (modproto.SetupFactsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	var result modproto.SetupFactsResult
	err := c.composeCall(ctx, "compose/setup/facts", modproto.SetupFactsRequest{}, &result)
	return result, err
}

// SetupTools checks host setup tools and harnesses.
func (c *Client) SetupTools(ctx context.Context) (modproto.SetupToolsResult, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	var result modproto.SetupToolsResult
	err := c.composeCall(ctx, "compose/setup/tools", modproto.SetupToolsRequest{}, &result)
	return result, err
}

// SetupCatalog reads Store registrations for status or setup.
func (c *Client) SetupCatalog(ctx context.Context, setup bool) (modproto.SetupCatalogResult, error) {
	if !setup {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	var result modproto.SetupCatalogResult
	err := c.composeCall(ctx, "compose/setup/catalog", modproto.SetupCatalogRequest{Setup: setup}, &result)
	return result, err
}

// SetupRegister registers the default Store unless removed.
func (c *Client) SetupRegister(ctx context.Context) (modproto.SetupRegisterResult, error) {
	var result modproto.SetupRegisterResult
	err := c.composeCall(ctx, "compose/setup/register", modproto.SetupRegisterRequest{}, &result)
	return result, err
}

// SetupBuild builds basic from the selected Store.
func (c *Client) SetupBuild(ctx context.Context, store string) error {
	var result modproto.SetupBuildResult
	return c.composeCall(ctx, "compose/setup/build", modproto.SetupBuildRequest{Store: store}, &result)
}
