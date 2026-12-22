package imgstore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
)

func ValidDigest(d string) bool             { return digestPattern.MatchString(d) }
func (s Store) SnapshotDir(d string) string { return filepath.Join(s.Dir, "snapshots", d) }

func (s Store) OpenReference(ref string) (archive.Image, error) {
	return s.OpenReferenceContext(context.Background(), ref)
}
func (s Store) OpenReferenceContext(ctx context.Context, ref string) (archive.Image, error) {
	if err := ctx.Err(); err != nil {
		return archive.Image{}, err
	}
	if ValidDigest(strings.TrimPrefix(ref, "sha256:")) {
		return s.OpenDigest("", strings.TrimPrefix(ref, "sha256:"))
	}
	if n, d, ok := strings.Cut(ref, "@"); ok {
		if n == "" {
			return archive.Image{}, errors.New("expected repository before digest")
		}
		return s.OpenDigest(n, strings.TrimPrefix(d, "sha256:"))
	}
	r, err := ParseRef(ref)
	if err != nil {
		return archive.Image{}, err
	}
	return s.openContext(ctx, r)
}

// OpenDigest reads the published tree even after its last tag moved.
func (s Store) OpenDigest(name, d string) (archive.Image, error) {
	if !ValidDigest(d) {
		return archive.Image{}, errors.New("invalid image digest")
	}
	if err := paths.CheckImagesDir(s.Dir); err != nil {
		return archive.Image{}, err
	}
	var info archive.Manifest
	if name != "" {
		if err := CheckName(name); err != nil {
			return archive.Image{}, err
		}
		var err error
		info, err = s.listManifest(name, d)
		if errors.Is(err, os.ErrNotExist) {
			return archive.Image{}, ErrNotFound
		}
		if err != nil {
			return archive.Image{}, err
		}
	}
	img, err := s.snapshot(d)
	if err != nil {
		return archive.Image{}, err
	}
	img.Manifest.Name = name
	img.Manifest.BuiltAt = info.BuiltAt
	img.Manifest.Digest = d
	return img, nil
}

func (s Store) snapshot(d string) (archive.Image, error) {
	_, cfg, err := s.metadata(d)
	if err != nil {
		return archive.Image{}, err
	}
	dir := s.SnapshotDir(d)
	var members []archive.Member
	var total int64
	dirs := map[string]bool{}
	err = filepath.WalkDir(dir, func(file string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		if entry.IsDir() {
			if mode.Perm() != 0700 || len(dirs) > 8192 {
				return errors.New("invalid snapshot directory")
			}
			dirs[file] = true
			return nil
		}
		for parent := filepath.Dir(file); dirs[parent]; parent = filepath.Dir(parent) {
			delete(dirs, parent)
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink != 1 {
			return errors.New("linked snapshot file")
		}
		total += info.Size()
		if !mode.IsRegular() || (mode != 0400 && mode != 0500) || total > maxExpanded || len(members) >= 4096 {
			return fmt.Errorf("invalid file in agent image snapshot")
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		members = append(members, archive.Member{Name: filepath.ToSlash(rel), Mode: int64(mode) | 0200, Body: body})
		return nil
	})
	if err != nil {
		return archive.Image{}, err
	}
	if len(dirs) > 0 {
		return archive.Image{}, errors.New("unexpected empty directory in snapshot")
	}
	return verifyTree(members, cfg)
}
