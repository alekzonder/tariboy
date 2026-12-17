package daemon

import (
	"context"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/storeproto"
)

// moduleSetupCatalog adapts the private Stores services to onboarding.Catalog.
type moduleSetupCatalog struct {
	gateway *gateway.Gateway
}

func (c moduleSetupCatalog) List(ctx context.Context) ([]storeproto.Registration, error) {
	return c.read(ctx, true)
}

func (c moduleSetupCatalog) Registrations(ctx context.Context) ([]storeproto.Registration, error) {
	return c.read(ctx, false)
}

func (c moduleSetupCatalog) read(ctx context.Context, setup bool) ([]storeproto.Registration, error) {
	var out storeproto.CatalogReadResult
	err := c.gateway.CallBundledService(ctx, bundled.StoreProvider, storeproto.CatalogReadService, storeproto.CatalogReadRequest{Setup: setup}, &out)
	if err != nil {
		return nil, err
	}
	regs := make([]storeproto.Registration, len(out.Registrations))
	for i, r := range out.Registrations {
		regs[i] = storeproto.Registration{Name: r.Name, Source: r.Source}
	}
	return regs, nil
}

func (c moduleSetupCatalog) Add(ctx context.Context, name, source, ref string) (storeproto.Registration, error) {
	var out storeproto.Registration
	req := storeproto.CatalogAddRequest{Name: name, Source: source, Ref: ref}
	err := c.gateway.CallBundledService(ctx, bundled.StoreProvider, storeproto.CatalogAddService, req, &out)
	return out, err
}
