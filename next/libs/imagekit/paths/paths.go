// Package paths resolves the Tariboy state directory layout.
package paths

import (
	"path/filepath"
)

// Home is the Tariboy base directory.
type Home string

func (h Home) join(parts ...string) string {
	return filepath.Join(append([]string{string(h)}, parts...)...)
}

// ImagesDir is the directory of installed images.
func (h Home) ImagesDir() string { return h.join("images") }

// RunRoot is the parent of all per-run directories.
func (h Home) RunRoot() string { return h.join("run") }

// RunDir is the run directory of one image digest and harness.
func (h Home) RunDir(digest, harness string) string { return h.join("run", digest, harness) }

// CacheDir is the download and build cache.
func (h Home) CacheDir() string { return h.join("cache") }

// SourcesDir is the directory of image sources.
func (h Home) SourcesDir() string { return h.join("sources") }
