package image

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// LatestImages reads a validated batch in request order. Each name is locked
// independently, so the batch is not a snapshot across images.
func (s *Store) LatestImages(ctx context.Context, req modproto.LatestImagesRequest) (modproto.LatestImagesResponse, error) {
	if err := ctx.Err(); err != nil {
		return modproto.LatestImagesResponse{}, err
	}
	rows := make([]modproto.LatestImage, len(req.Names))
	for i, name := range req.Names {
		err := s.WithRefLock(name, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			rows[i] = s.latestImage(name)
			return ctx.Err()
		})
		if err != nil {
			return modproto.LatestImagesResponse{}, err
		}
	}
	return modproto.LatestImagesResponse{Rows: rows}, nil
}

func (s *Store) latestImage(name string) modproto.LatestImage {
	ref := Ref{Name: name, Tag: "latest"}
	manifest, err := s.Inspect(ref)
	if err != nil {
		// Only an absent pointer means missing. A broken target is a read error.
		exists, statErr := s.TagExists(ref)
		if statErr != nil {
			err = statErr
		} else if !exists {
			return modproto.LatestImage{Name: name, Status: "missing"}
		}
		return modproto.LatestImage{Name: name, Status: "error", Error: err.Error()}
	}
	if manifest.ImageVersion == "" {
		return modproto.LatestImage{Name: name, Status: "unversioned"}
	}
	return modproto.LatestImage{Name: name, Status: "built", Version: manifest.ImageVersion}
}
