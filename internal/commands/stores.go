package commands

import (
	"net/http"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/onboarding"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/stores"
)

func storeCatalog(c *registry.Ctx) *stores.Catalog {
	if c.Store == nil {
		return stores.New(nil, c.BaseDir, imageStore(c))
	}
	return stores.New(c.Store.DB, c.BaseDir, imageStore(c))
}

func storeError(err error) error {
	status, code := stores.ClassifyError(err)
	if code == "" {
		return err
	}
	return api.UserError{Code: code, Msg: err.Error(), Status: status}
}

func storeAdd() registry.Command {
	return registry.WithResult[StoreView](registry.Command{Path: "store.add", Summary: "Register a local or Git Store", Args: []registry.Arg{
		{Name: "name", Type: registry.String, Required: true, Help: "Store name"},
		{Name: "source", Type: registry.String, Required: true, Help: "absolute local directory or Git source"},
		{Name: "ref", Flag: "ref", Type: registry.String, Help: "branch, tag or commit to check out; Git Stores only"},
	}, HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/stores"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		store, err := storeCatalog(c).Add(p.Ctx, p.String("name"), p.String("source"), p.String("ref"))
		if err != nil {
			return nil, storeError(err)
		}
		return StoreView(store), nil
	}})
}

func storeList() registry.Command {
	return registry.WithResult[[]StoreView](registry.Command{Path: "store.list", Summary: "List registered Stores", HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/stores"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		list, err := storeCatalog(c).List(p.Ctx)
		if err != nil {
			return nil, storeError(err)
		}
		return convertSlice(list, func(s stores.Store) StoreView { return StoreView(s) }), nil
	}})
}

func storeShow() registry.Command {
	return registry.WithResult[StoreDetail](registry.Command{Path: "store.show", Summary: "Show a Store and its images", Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/stores/{name}"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		detail, err := storeCatalog(c).Detail(p.Ctx, p.String("name"))
		if err != nil {
			return nil, storeError(err)
		}
		return storeDetail(detail), nil
	}})
}

func storeRefresh() registry.Command {
	return registry.WithResult[StoreDetail](registry.Command{Path: "store.refresh", Summary: "Refresh a Store", Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/stores/{name}/refresh"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		detail, err := storeCatalog(c).Refresh(p.Ctx, p.String("name"))
		if err != nil {
			return nil, storeError(err)
		}
		return storeDetail(detail), nil
	}})
}

func storeAuto() registry.Command {
	return registry.WithResult[StoreDetail](registry.Command{Path: "store.auto", Summary: "Set a Store's automatic refresh and build policy", Args: []registry.Arg{
		{Name: "name", Type: registry.String, Required: true, Help: "Store name"},
		{Name: "interval", Flag: "interval", Type: registry.Int, Help: "refresh interval in whole minutes; 0 disables automatic builds"},
		{Name: "image", Flag: "image", Type: registry.String, Repeatable: true, Help: "Store image selected for automatic builds"},
	}, HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/stores/{name}/auto"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		detail, err := storeCatalog(c).SetAuto(p.Ctx, p.String("name"), p.IntOr("interval", 0), p.Strings("image"))
		if err != nil {
			return nil, storeError(err)
		}
		return storeDetail(detail), nil
	}})
}

func storeRef() registry.Command {
	return registry.WithResult[StoreDetail](registry.Command{Path: "store.ref", Summary: "Check a Git Store out at a branch, tag or commit", Args: []registry.Arg{
		{Name: "name", Type: registry.String, Required: true, Help: "Store name"},
		{Name: "ref", Type: registry.String, Required: true, Help: `branch, tag or commit; "" follows the default branch`},
	}, HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/stores/{name}/ref"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		detail, err := storeCatalog(c).SetRef(p.Ctx, p.String("name"), p.String("ref"))
		if err != nil {
			return nil, storeError(err)
		}
		return storeDetail(detail), nil
	}})
}

func storeRemove() registry.Command {
	return registry.WithResult[StoreRemoveResult](registry.Command{Path: "store.remove", Summary: "Remove a Store registration", Args: []registry.Arg{{Name: "name", Type: registry.String, Required: true}}, HTTP: &registry.HTTPRoute{Method: http.MethodDelete, Path: "/api/stores/{name}"}, Handler: func(c *registry.Ctx, p registry.Request) (any, error) {
		removed, err := storeCatalog(c).Remove(p.Ctx, p.String("name"))
		if err != nil {
			return nil, storeError(err)
		}
		// The daemon never registers a removed default Store again by itself.
		if err := onboarding.MarkRemoved(c.Store, removed, onboardingSource(c)); err != nil {
			return nil, err
		}
		return StoreRemoveResult{Removed: true}, nil
	}})
}
