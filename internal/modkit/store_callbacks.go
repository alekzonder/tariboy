package modkit

import (
	"context"
	"errors"
	"fmt"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// ErrStoreCallbackUnknown means the core may already have applied the request.
// A missing acknowledgement must never trigger an automatic retry.
var ErrStoreCallbackUnknown = errors.New("store callback outcome unknown")

// BuildAgentImage waits for the agent's synchronous build under the caller's context.
func (c *Client) BuildAgentImage(ctx context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	var result modproto.AgentImageBuildResult
	if err := c.storeCallback(ctx, "images/agent-build", req, &result); err != nil {
		return modproto.AgentImageBuildResult{}, err
	}
	if result.Name != req.Name || req.Tag != "" && (result.Tag != req.Tag || len(result.Tags) != 1) {
		return modproto.AgentImageBuildResult{}, fmt.Errorf("%w: unexpected image or tag", ErrStoreCallbackUnknown)
	}
	return result, nil
}

// BuildAutoImage waits for one build. Canceling the wait leaves a started
// operation running in the core. Release the catalog lock before calling.
func (c *Client) BuildAutoImage(ctx context.Context, selector string) error {
	return c.storeCallback(ctx, "images/auto-build", modproto.AutoImageBuildRequest{Selector: selector}, new(modproto.StoreCallbackResult))
}

// StoreRemoved reports the registration after a successful catalog deletion.
func (c *Client) StoreRemoved(ctx context.Context, req modproto.StoreRemovedRequest) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return c.storeCallback(ctx, "stores/removed", req, new(modproto.StoreCallbackResult))
}

func (c *Client) storeCallback(ctx context.Context, path string, in, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	resp, err := c.postNoRedirect(ctx, path, in)
	if err == nil {
		defer resp.Body.Close()
		err = decodeImageReply(ctx, resp, out)
	}
	var refusal *modproto.ServiceError
	if err == nil || errors.As(err, &refusal) {
		return err
	}
	// A transport failure can follow a write. Keep its cause without
	// classifying the core as unreachable.
	var transport *transportError
	if errors.As(err, &transport) {
		err = transport.err
	}
	return fmt.Errorf("%w: %w", ErrStoreCallbackUnknown, err)
}
