package daemon

import (
	"time"

	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/version"
)

// ensureBare rebuilds bare:latest on every daemon start. The daemon owns the
// image, so it always matches this release's image contract, whatever an
// earlier release left in the store. Its image_version is the daemon version:
// a restart of one release reuses the archive of the same content, and a new
// release moves the tag to a new id while earlier archives stay for agents
// pinned to them. The build is forced: the daemon owns this image, so a
// development build that changes its content under one version replaces it.
func ensureBare(s *image.Store, clock func() time.Time) error {
	return s.WithRefLock(image.BareRef.Name, func() error {
		_, _, err := image.BuildV2Publish(&imagefile.V2{SchemaVersion: 2, ImageVersion: version.Version}, imagefile.ResolveRoots{}, image.BareRef, s, clock, nil, image.PublishOptions{Force: true})
		return err
	})
}
