package imgstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/tbox/internal/flock"
)

// Migrate copies valid tagged images from the former default tbox home once.
// Existing tags win. Keep the originals for recovery and explicit TBOX_HOME.
func (s Store) Migrate(oldDir string) error {
	marker := filepath.Join(s.Dir, ".tbox-migrated")
	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	oldInfo, err := os.Stat(oldDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	unlock, err := flock.Images(s.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := os.Lstat(marker); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return err
	}
	info, err := os.Stat(s.Dir)
	if err != nil || os.SameFile(info, oldInfo) {
		return err
	}
	old := Store{Dir: oldDir}
	entries, err := old.List()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name == "bare" || CheckName(entry.Name) != nil {
			continue
		}
		if err := s.migrateTag(old, Ref{entry.Name, entry.Tag}); err != nil {
			return fmt.Errorf("migrate tbox image %s:%s: %w", entry.Name, entry.Tag, err)
		}
	}
	return WriteFileAtomic(marker, nil)
}

func (s Store) migrateTag(old Store, ref Ref) error {
	tagPath := filepath.Join(s.tagsDir(ref.Name), ref.Tag)
	if _, err := os.Lstat(tagPath); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// A damaged legacy image stays in the old store.
	img, err := old.Open(ref)
	if err != nil || img.Manifest.Name != ref.Name {
		return nil
	}
	var metadata *sourceRecord
	if rec, ok := old.readRecord(ref.Name); ok && rec.Digest == img.Manifest.Digest {
		if _, err := os.Lstat(filepath.Join(s.nameDir(ref.Name), sourceFile)); errors.Is(err, fs.ErrNotExist) {
			metadata = &rec
		}
	}
	_, err = s.publishLocked(ref.Name, img, []string{ref.Tag}, false, metadata)
	return err
}
