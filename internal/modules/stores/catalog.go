package stores

import (
	"context"

	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

func catalogRead(ctx context.Context, c *stores.Catalog, req storeproto.CatalogReadRequest) (storeproto.CatalogReadResult, error) {
	read := c.Registrations
	if req.Setup {
		read = c.List
	}
	registrations, err := read(ctx)
	if err != nil {
		return storeproto.CatalogReadResult{}, sourceError(err)
	}
	sources := make([]storeproto.RegistrationSource, len(registrations))
	for i, reg := range registrations {
		sources[i] = storeproto.RegistrationSource{Name: reg.Name, Source: reg.Source}
	}
	return storeproto.CatalogReadResult{Registrations: sources}, nil
}

func catalogAdd(ctx context.Context, c *stores.Catalog, req storeproto.CatalogAddRequest) (storeproto.Registration, error) {
	reg, err := c.Add(ctx, req.Name, req.Source, req.Ref)
	if err != nil {
		return storeproto.Registration{}, sourceError(err)
	}
	return reg, nil
}
