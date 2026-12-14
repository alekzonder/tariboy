package stores

import (
	"context"
	"errors"
	"net/http"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

func (m *Module) commands() []modkit.Command {
	return []modkit.Command{
		modkit.WithResult[StoreView](modkit.Command{
			Command: modproto.Command{
				Path: "store.add", Summary: "Register a local or Git Store",
				Args: []modproto.Arg{
					{Name: "name", Type: modproto.ArgString, Required: true, Help: "Store name"},
					{Name: "source", Type: modproto.ArgString, Required: true, Help: "absolute local directory or Git source"},
					{Name: "ref", Flag: "ref", Type: modproto.ArgString, Help: "branch, tag or commit to check out; Git Stores only"},
				},
				HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/stores"},
			},
			Handler: m.command((*state).storeAdd),
		}),
		modkit.WithResult[[]StoreView](modkit.Command{
			Command: modproto.Command{
				Path: "store.list", Summary: "List registered Stores",
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/stores"},
			},
			Handler: m.command((*state).storeList),
		}),
		modkit.WithResult[StoreDetail](modkit.Command{
			Command: modproto.Command{
				Path: "store.show", Summary: "Show a Store and its images",
				Args: []modproto.Arg{{Name: "name", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodGet, Path: "/api/stores/{name}"},
			},
			Handler: m.command((*state).storeShow),
		}),
		modkit.WithResult[StoreDetail](modkit.Command{
			Command: modproto.Command{
				Path: "store.refresh", Summary: "Refresh a Store",
				Args: []modproto.Arg{{Name: "name", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/stores/{name}/refresh"},
			},
			Handler: m.command((*state).storeRefresh),
		}),
		modkit.WithResult[StoreDetail](modkit.Command{
			Command: modproto.Command{
				Path: "store.auto", Summary: "Set a Store's automatic refresh and build policy",
				Args: []modproto.Arg{
					{Name: "name", Type: modproto.ArgString, Required: true, Help: "Store name"},
					{Name: "interval", Flag: "interval", Type: modproto.ArgInt, Help: "refresh interval in whole minutes; 0 disables automatic builds"},
					{Name: "image", Flag: "image", Type: modproto.ArgString, Repeatable: true, Help: "Store image selected for automatic builds"},
				},
				HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/stores/{name}/auto"},
			},
			Handler: m.command((*state).storeAuto),
		}),
		modkit.WithResult[StoreDetail](modkit.Command{
			Command: modproto.Command{
				Path: "store.ref", Summary: "Check a Git Store out at a branch, tag or commit",
				Args: []modproto.Arg{
					{Name: "name", Type: modproto.ArgString, Required: true, Help: "Store name"},
					{Name: "ref", Type: modproto.ArgString, Required: true, Help: `branch, tag or commit; "" follows the default branch`},
				},
				HTTP: &modproto.HTTPRoute{Method: http.MethodPost, Path: "/api/stores/{name}/ref"},
			},
			Handler: m.command((*state).storeRef),
		}),
		modkit.WithResult[StoreRemoveResult](modkit.Command{
			Command: modproto.Command{
				Path: "store.remove", Summary: "Remove a Store registration",
				Args: []modproto.Arg{{Name: "name", Type: modproto.ArgString, Required: true}},
				HTTP: &modproto.HTTPRoute{Method: http.MethodDelete, Path: "/api/stores/{name}"},
			},
			Handler: m.command((*state).storeRemove),
		}),
	}
}

// The gateway has already bound the arguments, including an explicit empty ref.
func (m *Module) command(run func(*state, context.Context, modkit.Params) (any, error)) func(context.Context, modkit.Request) (any, error) {
	return func(ctx context.Context, req modkit.Request) (any, error) {
		s, ctx, done := m.begin(ctx)
		if s == nil {
			return nil, unavailable
		}
		defer done()
		result, err := run(s, ctx, req.Params)
		if err != nil {
			if status, code := stores.ClassifyError(err); code != "" {
				return nil, modkit.Error{Status: status, Code: code, Msg: err.Error()}
			}
			return nil, callbackError(err)
		}
		return result, nil
	}
}

func callbackError(err error) error {
	if e, ok := errors.AsType[*modproto.ServiceError](err); ok {
		return modkit.Error{Status: e.Status, Code: e.Code, Msg: e.Msg, Data: e.Data}
	}
	return modkit.Error{Status: http.StatusInternalServerError, Code: "internal", Msg: "internal error, see daemon log"}
}

func (s *state) storeAdd(ctx context.Context, p modkit.Params) (any, error) {
	reg, err := s.catalog.Add(ctx, p.String("name"), p.String("source"), p.String("ref"))
	return StoreView(reg), err
}

func (s *state) storeList(ctx context.Context, _ modkit.Params) (any, error) {
	list, err := s.catalog.List(ctx)
	return convertSlice(list, func(reg stores.Store) StoreView { return StoreView(reg) }), err
}

func (s *state) storeShow(ctx context.Context, p modkit.Params) (any, error) {
	detail, err := s.catalog.Detail(ctx, p.String("name"))
	return storeDetail(detail), err
}

func (s *state) storeRefresh(ctx context.Context, p modkit.Params) (any, error) {
	detail, err := s.catalog.Refresh(ctx, p.String("name"))
	return storeDetail(detail), err
}

func (s *state) storeAuto(ctx context.Context, p modkit.Params) (any, error) {
	detail, err := s.catalog.SetAuto(ctx, p.String("name"), int(p.Int64("interval")), p.Strings("image"))
	return storeDetail(detail), err
}

func (s *state) storeRef(ctx context.Context, p modkit.Params) (any, error) {
	detail, err := s.catalog.SetRef(ctx, p.String("name"), p.String("ref"))
	return storeDetail(detail), err
}

func (s *state) storeRemove(ctx context.Context, p modkit.Params) (any, error) {
	if err := s.lockSetup(ctx); err != nil {
		return nil, err
	}
	defer s.unlockSetup()
	removed, err := s.catalog.Remove(ctx, p.String("name"))
	if err != nil {
		return nil, err
	}
	// Remove has committed and released the catalog lock. Never replay a
	// deletion or notification if the response is lost.
	err = s.core.StoreRemoved(ctx, modproto.StoreRemovedRequest{Name: removed.Name, Source: removed.Source})
	if err != nil {
		return nil, err
	}
	return StoreRemoveResult{Removed: true}, nil
}
