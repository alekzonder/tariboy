package modkit

import (
	"context"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// LatestImages reads the status and version of each published latest tag in request order.
func (c *Client) LatestImages(ctx context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	var out modproto.LatestImagesResponse
	if err := c.postRead(ctx, callTimeout, "images/latest", req, &out); err != nil {
		return modproto.LatestImagesResponse{}, err
	}
	if err := out.Validate(req.Names); err != nil {
		return modproto.LatestImagesResponse{}, err
	}
	return out, nil
}
