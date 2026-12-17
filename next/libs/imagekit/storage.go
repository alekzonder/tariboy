package imagekit

import (
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

func LockImages(dir string) (func(), error)      { return flock.Images(dir) }
func LockImage(dir, name string) (func(), error) { return flock.Image(dir, name) }

// BuildSource returns the last local source only when it built this exact image.
func BuildSource(dir, name, digest string) string {
	return (imgstore.Store{Dir: dir}).BuildSource(name, digest)
}
