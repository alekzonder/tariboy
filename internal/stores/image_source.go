package stores

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/internal/imagefile"
)

// ImagefileError identifies a source parse or assembly failure.
type ImagefileError struct{ Err error }

func (e *ImagefileError) Error() string { return e.Err.Error() }
func (e *ImagefileError) Unwrap() error { return e.Err }

// ImageSource holds the catalog lock and any temporary build directories.
// Path names the selected image before assembly. SourcePath always names the
// image in the working copy. A single caller owns the source until Close.
type ImageSource struct {
	PreparedBuild
	SourcePath string
	Commit     string
	LockDigest string

	buildRoot      string
	check          *LockCheck
	prepared       bool
	removeAssembly func()
	release        func()
}

// OpenImageSource selects a working copy or exports HEAD without installing
// skills. The caller must Close the source even if validation or Prepare fails.
func (c *Catalog) OpenImageSource(ctx context.Context, selector string, automatic bool) (*ImageSource, error) {
	s := &ImageSource{buildRoot: filepath.Join(c.BaseDir, "image-build")}
	if !automatic {
		selected, release, err := c.PrepareBuild(ctx, selector)
		if err != nil {
			return nil, err
		}
		s.PreparedBuild, s.SourcePath, s.release = selected, selected.Path, release
		return s, nil
	}

	export, release, err := c.PrepareAutoBuild(ctx, selector)
	if err != nil {
		return nil, err
	}
	check, err := NewLockCheck(export.Root, export.Path)
	if err != nil {
		release()
		return nil, &ImagefileError{Err: err}
	}
	s.PreparedBuild, s.SourcePath, s.release = export.PreparedBuild, export.SourcePath, release
	s.Commit, s.LockDigest, s.check = export.Commit, check.Digest(), check
	return s, nil
}

// Prepare installs the locks once and returns the directory to capture.
// Absolute paths in the assembly can still refer to the exported source.
func (s *ImageSource) Prepare(ctx context.Context, pluginsDir string, out io.Writer) (string, error) {
	if s.release == nil {
		return "", errors.New("image source is closed")
	}
	if s.prepared {
		return "", errors.New("image source already prepared")
	}
	s.prepared = true
	if err := ctx.Err(); err != nil {
		return "", err
	}
	src, err := imagefile.ParseV2(s.Path)
	if err != nil {
		return "", &ImagefileError{Err: err}
	}
	if out == nil {
		out = io.Discard
	}
	install := func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.check != nil {
			if err := s.check.Record(dir); err != nil {
				return err
			}
		}
		return RestoreLock(ctx, dir, out)
	}
	if len(src.Extends) == 0 {
		fmt.Fprintln(out, "restore the skills locks")
	} else {
		fmt.Fprintln(out, "restore the Store skills lock")
	}
	if err := install(filepath.Dir(filepath.Dir(s.Path))); err != nil {
		return "", err
	}
	build := s.Path
	if len(src.Extends) == 0 {
		if err := install(s.Path); err != nil {
			return "", err
		}
	} else {
		fmt.Fprintf(out, "assemble the extends chain: %s\n", strings.Join(src.Extends, ", "))
		build, s.removeAssembly, err = imagefile.Assemble(s.Path, s.buildRoot, imagefile.ResolveRoots{Plugins: pluginsDir}, install)
		if err != nil {
			return "", &ImagefileError{Err: err}
		}
	}
	if s.check != nil {
		fmt.Fprintln(out, "verify the installed skills against skills-lock.json")
		if err := s.check.Verify(); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return build, nil
}

// Close removes the assembly before releasing the export and catalog lock.
func (s *ImageSource) Close() {
	if s.release == nil {
		return
	}
	if s.removeAssembly != nil {
		s.removeAssembly()
	}
	s.release()
	s.release = nil
}
