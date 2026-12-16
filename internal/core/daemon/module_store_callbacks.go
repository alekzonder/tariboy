package daemon

import (
	"context"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/storeproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type moduleCallbacks struct {
	setup   *onboarding.Host
	manager *loop.Manager
	reg     *registry.Registry
	cctx    *registry.Ctx
}

func (c moduleCallbacks) BuildAgentImage(ctx context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	result, err := c.manager.BuildAgentImage(ctx, req)
	return result, storeCallbackError(err)
}

func (c moduleCallbacks) BuildAutoImage(ctx context.Context, selector string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return storeCallbackError(callImageBuild(ctx, c.reg, c.cctx, selector, "auto"))
}

func (c moduleCallbacks) StoreRemoved(ctx context.Context, req modproto.StoreRemovedRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The catalog has already removed this registration. A later one may
	// have reused the same name.
	removed := storeproto.Registration{Name: req.Name, Source: req.Source}
	return onboarding.MarkRemoved(c.cctx.Store, removed, c.setup.DefaultSource())
}

// Route public build diagnostics through the module API's bounded error writer.
// Unmapped errors stay private and are logged by the normal API error handler.
func storeCallbackError(err error) error {
	if err == nil {
		return nil
	}
	status, code, msg, data, ok := api.ErrorResponse(err)
	if !ok {
		return err
	}
	return &modproto.ServiceError{Status: status, Code: code, Msg: msg, Data: data}
}
