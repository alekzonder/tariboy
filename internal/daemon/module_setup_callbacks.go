package daemon

import (
	"context"
	"sync/atomic"

	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/onboarding"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/toolcheck"
)

type moduleSetupCallbacks struct {
	cctx    *registry.Ctx
	claimed atomic.Bool
}

func (c *moduleSetupCallbacks) SetupClaim(ctx context.Context) (modproto.SetupClaimResult, error) {
	if err := ctx.Err(); err != nil {
		return modproto.SetupClaimResult{}, err
	}
	s := c.cctx.Onboarding
	return modproto.SetupClaimResult{
		Source:             s.DefaultSource(),
		Automatic:          !s.Off,
		Claimed:            !s.Off && c.claimed.CompareAndSwap(false, true),
		CatalogStartupWait: s.CatalogStartupWait,
	}, nil
}

func (c *moduleSetupCallbacks) SetupFacts(ctx context.Context) (modproto.SetupFactsResult, error) {
	s := c.cctx.Onboarding
	marker, _, err := s.DB.ConfigGet(onboarding.ConfigKey)
	if err != nil {
		return modproto.SetupFactsResult{}, err
	}
	list, err := s.Images.List()
	if err != nil {
		return modproto.SetupFactsResult{}, err
	}
	out := modproto.SetupFactsResult{Marker: marker, Tags: []modproto.SetupTag{}}
	for _, m := range list {
		if m.Name == onboarding.StarterImage {
			out.Tags = append(out.Tags, modproto.SetupTag{Tag: m.Tag, BuiltAt: m.BuiltAt})
		}
	}
	return out, ctx.Err()
}

func (c *moduleSetupCallbacks) SetupTools(ctx context.Context) (modproto.SetupToolsResult, error) {
	var out modproto.SetupToolsResult
	for _, name := range []string{"git", "npx"} {
		tool, missing := toolcheck.Missing(name)
		out.Tools = append(out.Tools, modproto.SetupTool{Name: name, Found: !missing, Install: tool.Install})
	}
	for _, h := range toolcheck.Harnesses() {
		out.Harnesses = append(out.Harnesses, modproto.SetupTool{Name: h.Type, Found: h.Found, Install: h.Install})
	}
	return out, ctx.Err()
}

func (c *moduleSetupCallbacks) SetupCatalog(ctx context.Context, req modproto.SetupCatalogRequest) (modproto.SetupCatalogResult, error) {
	catalog := c.cctx.Onboarding.Catalog
	read := catalog.Registrations
	if req.Setup {
		read = catalog.List
	}
	rows, err := read(ctx)
	if err != nil {
		return modproto.SetupCatalogResult{}, err
	}
	out := modproto.SetupCatalogResult{Registrations: make([]modproto.SetupRegistration, len(rows))}
	for i, r := range rows {
		out.Registrations[i] = modproto.SetupRegistration{Name: r.Name, Source: r.Source}
	}
	return out, nil
}

func (c *moduleSetupCallbacks) SetupRegister(ctx context.Context) (modproto.SetupRegisterResult, error) {
	added, ok, err := c.cctx.Onboarding.RegisterDefault(ctx)
	if err != nil {
		return modproto.SetupRegisterResult{}, err
	}
	return modproto.SetupRegisterResult{Name: added.Name, Removed: !ok}, nil
}

func (c *moduleSetupCallbacks) SetupBuild(ctx context.Context, req modproto.SetupBuildRequest) (modproto.SetupBuildResult, error) {
	if !imagecontract.ValidName(req.Store) {
		return modproto.SetupBuildResult{}, &modproto.ServiceError{Status: 400, Code: "bad_request", Msg: "invalid Store name"}
	}
	if err := ctx.Err(); err != nil {
		return modproto.SetupBuildResult{}, err
	}
	// Build uses callImageBuild with the host's fixed onboarding initiator.
	err := c.cctx.Onboarding.Build(ctx, req.Store+"/"+onboarding.StarterImage)
	return modproto.SetupBuildResult{Completed: err == nil}, storeCallbackError(err)
}
