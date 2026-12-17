package imgstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
)

// ValidDigest reports whether s is a canonical content digest.
func ValidDigest(s string) bool { return digestPattern.MatchString(s) }

// OpenDigest reads a content-addressed archive even after its last tag moved.
// With no name, search all images for this digest.
func (s Store) OpenDigest(name, digest string) (archive.Image, error) {
	if !ValidDigest(digest) {
		return archive.Image{}, fmt.Errorf("invalid image digest %q", digest)
	}
	if name != "" {
		if err := CheckName(name); err != nil {
			return archive.Image{}, err
		}
		return s.openDigest(name, digest)
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return archive.Image{}, err
	}
	for _, entry := range entries {
		if entry.IsDir() && CheckName(entry.Name()) == nil {
			img, err := s.openDigest(entry.Name(), digest)
			if !errors.Is(err, ErrNotFound) {
				return img, err
			}
		}
	}
	return archive.Image{}, fmt.Errorf("%w: %s", ErrNotFound, digest)
}

func (s Store) openDigest(name, digest string) (archive.Image, error) {
	unlock, err := s.lock(name)
	if err != nil {
		return archive.Image{}, err
	}
	defer unlock()
	return ReadSnapshot(s.refsDir(name), digest)
}

// WriteSnapshot atomically pins a verified image in a private directory.
func WriteSnapshot(dir string, img archive.Image) error {
	if !ValidDigest(img.Manifest.Digest) {
		return errors.New("invalid image digest")
	}
	return writeAtomic(dir, img.Manifest.Digest+refSuffix, img.Write)
}

// ReadSnapshot verifies the archive against the requested content digest.
func ReadSnapshot(dir, digest string) (archive.Image, error) {
	if !ValidDigest(digest) {
		return archive.Image{}, fmt.Errorf("invalid image digest %q", digest)
	}
	f, err := os.Open(filepath.Join(dir, digest+refSuffix))
	if errors.Is(err, os.ErrNotExist) {
		return archive.Image{}, fmt.Errorf("%w: %s", ErrNotFound, digest)
	}
	if err != nil {
		return archive.Image{}, err
	}
	defer f.Close()
	img, err := archive.Read(f)
	if err != nil {
		return archive.Image{}, err
	}
	if img.Manifest.Digest != digest {
		return archive.Image{}, fmt.Errorf("expected image digest %s, got %s", digest, img.Manifest.Digest)
	}
	return img, nil
}
