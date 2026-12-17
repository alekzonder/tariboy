package moduleapi

import (
	"context"
	"net/http"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/imagecontract"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// LatestImageReader reads each image's published latest tag in request order.
type LatestImageReader interface {
	LatestImages(context.Context, modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error)
}

func badImageNames(w http.ResponseWriter) {
	api.WriteErr(w, http.StatusBadRequest, "bad_request", "invalid image names")
}

func validImageNames(names []string) bool {
	if len(names) == 0 || len(names) > modproto.MaxLatestImages {
		return false
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if !imagecontract.ValidName(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

func (a *API) postLatestImages(w http.ResponseWriter, r *http.Request, id modulehost.Identity) {
	var req modproto.LatestImagesRequest
	if strictBody(w, r, &req, badImageNames, "names") == nil {
		return
	}
	if !validImageNames(req.Names) {
		badImageNames(w)
		return
	}
	if a.cfg.LatestImages == nil {
		unavailable(w, "latest image reader")
		return
	}
	a.serveRead(w, r, id, func() (any, error) {
		result, err := a.cfg.LatestImages.LatestImages(r.Context(), req)
		if err != nil {
			return nil, err
		}
		return result, result.Validate(req.Names)
	})
}
