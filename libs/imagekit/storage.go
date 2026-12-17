package imagekit

import (
	"path/filepath"

	"github.com/alekzonder/tariboy/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/libs/imagekit/imgstore"
)

func LockImages(dir string) (func(), error)      { return flock.Images(dir) }
func LockImage(dir, name string) (func(), error) { return flock.Image(dir, name) }

// MigrateImages imports the old default only into the shared default.
func MigrateImages(dir string, getenv func(string) string) error {
	home := getenv("HOME")
	if home == "" || getenv("TARIBOY_BASE_DIR") != "" || getenv("TBOX_HOME") != "" || dir != filepath.Join(home, ".tariboy", "images") {
		return nil
	}
	return (imgstore.Store{Dir: dir}).Migrate(filepath.Join(home, ".tbox", "images"))
}

// BuildSource returns the last local source only when it built this exact image.
func BuildSource(dir, name, digest string) string {
	return (imgstore.Store{Dir: dir}).BuildSource(name, digest)
}
