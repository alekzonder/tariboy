// Package paths resolves the tbox state directory layout.
package paths

import (
	"errors"
	"path/filepath"
)

// Home is the tbox root directory, shared with Tariboy unless TBOX_HOME is set.
type Home string

// Resolve honors an explicit private installation before the shared base.
func Resolve(getenv func(string) string) (Home, error) {
	if v := getenv("TBOX_HOME"); v != "" {
		return Home(v), nil
	}
	if v := getenv("TARIBOY_BASE_DIR"); v != "" {
		return Home(v), nil
	}
	if h := getenv("HOME"); h != "" {
		return Home(filepath.Join(h, ".tariboy-next")), nil
	}
	return "", errors.New("set TBOX_HOME, TARIBOY_BASE_DIR or HOME")
}

func (h Home) join(parts ...string) string {
	return filepath.Join(append([]string{string(h)}, parts...)...)
}

// ImagesDir is the directory of installed images.
func (h Home) ImagesDir() string { return h.join("images") }

// RunRoot is the parent of all per-run directories.
func (h Home) RunRoot() string { return h.join("run") }

// RunDir is the run directory of one image digest and harness.
func (h Home) RunDir(digest, harness string) string { return h.join("run", digest, harness) }

// StoreWorkdir is the shared Stores module catalog and managed tree root.
func (h Home) StoreWorkdir() Home { return Home(h.join("modules", "stores", "workdir")) }

// StoresDir is the directory of configured stores.
func (h Home) StoresDir() string { return h.join("stores") }

// CacheDir is the download and build cache.
func (h Home) CacheDir() string { return h.join("cache") }

// SourcesDir is the directory of image sources.
func (h Home) SourcesDir() string { return h.join("sources") }

// RunHome keeps tbox clean away from daemon sockets under <base>/run.
func (h Home) RunHome(getenv func(string) string) Home {
	if getenv("TBOX_HOME") != "" && filepath.Base(string(h)) != ".tariboy-next" {
		return h
	}
	return Home(h.join("tbox"))
}
