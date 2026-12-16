package modkit

import (
	"context"
	"errors"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// IterationImages reads the image snapshots of the requested iterations.
func (c *Client) IterationImages(ctx context.Context, req modproto.IterationImagesRequest) (modproto.IterationImagesResponse, error) {
	var out modproto.IterationImagesResponse
	if err := c.postRead(ctx, callTimeout, "iterations/images", req, &out); err != nil {
		return modproto.IterationImagesResponse{}, err
	}
	if out.Rows == nil {
		return modproto.IterationImagesResponse{}, errors.New("missing iteration images")
	}
	return out, nil
}

// AIUsageByIteration reads grouped usage and optionally the image versions
// from the same snapshot.
func (c *Client) AIUsageByIteration(ctx context.Context, req modproto.AIUsageByIterationRequest) (modproto.AIUsageByIterationResponse, error) {
	var out modproto.AIUsageByIterationResponse
	if err := c.postRead(ctx, callTimeout, "ai/usage/by-iteration", req, &out); err != nil {
		return modproto.AIUsageByIterationResponse{}, err
	}
	if out.Rows == nil || req.IncludeFallbackVersions && out.FallbackVersions == nil {
		return modproto.AIUsageByIterationResponse{}, errors.New("incomplete iteration usage")
	}
	for digest, version := range out.FallbackVersions {
		if digest == "" || version == "" {
			return modproto.AIUsageByIterationResponse{}, errors.New("invalid fallback version")
		}
	}
	return out, nil
}
