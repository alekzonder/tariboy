// Package imgstore manages local names, OCI blobs and verified role snapshots.
package imgstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/google/go-containerregistry/pkg/authn"
)

const (
	tmpPrefix     = ".tmp-"
	refSuffix     = ".ref"
	sourceFile    = "source.json"
	statCacheFile = "stat-cache.json"
)

// ErrNotFound marks a tag or ref that does not exist.
var ErrNotFound = errors.New("image not found")

var ErrTagChanged = errors.New("image tag already exists or changed")

// Store is the image store rooted at Dir.
type Store struct {
	Dir    string
	Shared bool
	// RegistryAuth resolves HTTPS registry credentials. A nil resolver is anonymous.
	RegistryAuth func(host string) (authn.Authenticator, error)
	// ExpectedTagDigest guards tag replacement under the publication lock. An empty digest requires a new tag.
	ExpectedTagDigest *string
}

// Entry is one tag of the listing.
type Entry struct {
	Name, Tag, Digest, BuiltAt string
}

func (s Store) nameDir(name string) string {
	return filepath.Join(s.Dir, "names", url.PathEscape(name))
}
func (s Store) refsDir(name string) string { return filepath.Join(s.nameDir(name), "refs") }
func (s Store) tagsDir(name string) string { return filepath.Join(s.nameDir(name), "tags") }

func (s Store) refPath(name, digest string) string {
	return filepath.Join(s.refsDir(name), digest+refSuffix)
}

// lock takes the lock of name, which keeps a prune from removing a reference
// that a publish is about to tag.
func (s Store) lock(name string) (func(), error) {
	return s.lockContext(context.Background(), name)
}
func (s Store) lockContext(ctx context.Context, name string) (func(), error) {
	unlock, err := flock.ImageContext(ctx, s.Dir, name)
	if err != nil {
		return nil, err
	}
	if err := paths.CheckImagesDir(s.Dir); err != nil {
		unlock()
		return nil, err
	}
	return unlock, nil
}

// StatCachePath is the file the build keeps its per-file hash cache in.
func (s Store) StatCachePath(name string) string {
	return filepath.Join(s.nameDir(name), statCacheFile)
}

// writeAtomic writes data to dir/file through a synced temporary file.
func writeAtomic(dir, file string, write func(io.Writer) error) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, tmpPrefix)
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := write(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, file))
}

// WriteFileAtomic writes data to path through a synced temporary file in the
// same directory.
func WriteFileAtomic(path string, data []byte) error {
	return writeAtomic(filepath.Dir(path), filepath.Base(path), func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

func (s Store) readTag(name, tag string) (string, error) {
	if err := CheckExistingName(name); err != nil {
		return "", err
	}
	if err := CheckTag(tag); err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(s.tagsDir(name), tag))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: %s:%s", ErrNotFound, name, tag)
	}
	if err != nil {
		return "", err
	}
	digest := strings.TrimSpace(string(data))
	if !digestPattern.MatchString(digest) {
		return "", fmt.Errorf("tag %s of %s holds %q, not an image digest", tag, name, digest)
	}
	return digest, nil
}

func (s Store) tags(name string) ([]string, error) {
	entries, err := os.ReadDir(s.tagsDir(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsRegular() && CheckTag(e.Name()) == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func checkPublish(name string, tags []string) error {
	if name == "bare" {
		return errors.New("image bare is managed by tariboyd")
	}
	if err := CheckName(name); err != nil {
		return err
	}
	for _, tag := range tags {
		if err := CheckTag(tag); err != nil {
			return err
		}
	}
	return nil
}

func (s Store) Publish(name string, img archive.Image, tags []string) ([]string, error) {
	img.Manifest.Name = name
	_, moved, err := s.PublishOCI(context.Background(), img, tags, "", "", "", false)
	return moved, err
}

func (s Store) publish(ctx context.Context, name, digest string, tags []string, force bool, rec *sourceRecord) ([]string, error) {
	if err := checkPublish(name, tags); err != nil {
		return nil, err
	}
	unlock, err := s.lockContext(ctx, name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.publishLocked(ctx, name, digest, tags, force, rec)
}

func (s Store) previousTag(name, tag string) (string, error) {
	old, err := s.readTag(name, tag)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return "", err
	}
	if s.ExpectedTagDigest != nil && old != *s.ExpectedTagDigest {
		return "", ErrTagChanged
	}
	return old, nil
}

func (s Store) publishLocked(ctx context.Context, name, digest string, tags []string, force bool, rec *sourceRecord) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(tags) == 0 && rec != nil {
		return nil, s.writeRecord(name, *rec)
	}
	before := map[string]string{}
	var moved []string
	for _, tag := range tags {
		if _, ok := before[tag]; ok {
			return nil, fmt.Errorf("duplicate tag %q", tag)
		}
		old, err := s.previousTag(name, tag)
		if err != nil {
			return nil, err
		}
		before[tag] = old
		if old != "" && old != digest {
			if !force {
				return nil, fmt.Errorf("%s:%s already exists with other content %s (use --force to move it)", name, tag, old)
			}
			moved = append(moved, tag)
		}
	}
	created := false
	if _, err := os.Stat(s.refPath(name, digest)); errors.Is(err, fs.ErrNotExist) {
		if err := WriteFileAtomic(s.refPath(name, digest), []byte(time.Now().UTC().Format(time.RFC3339Nano))); err != nil {
			return nil, err
		}
		created = true
	} else if err != nil {
		return nil, err
	}
	rollback := func(changed []string, cause error) error {
		var restore error
		for _, tag := range changed {
			path := filepath.Join(s.tagsDir(name), tag)
			if old := before[tag]; old == "" {
				restore = errors.Join(restore, os.Remove(path))
			} else if old != digest {
				restore = errors.Join(restore, WriteFileAtomic(path, []byte(old+"\n")))
			}
		}
		if created && restore == nil {
			restore = os.Remove(s.refPath(name, digest))
		}
		return errors.Join(cause, restore)
	}
	if err := ctx.Err(); err != nil {
		return nil, rollback(nil, err)
	}
	for i, tag := range tags {
		if before[tag] == digest {
			continue
		}
		if err := WriteFileAtomic(filepath.Join(s.tagsDir(name), tag), []byte(digest+"\n")); err != nil {
			return nil, rollback(tags[:i], err)
		}
	}
	if rec != nil {
		if err := s.writeRecord(name, *rec); err != nil {
			return nil, rollback(tags, err)
		}
	}
	return moved, nil
}

// Resolve returns the digest a ref points at and the path of its record.
func (s Store) Resolve(ref Ref) (string, string, error) {
	return s.ResolveContext(context.Background(), ref)
}
func (s Store) ResolveContext(ctx context.Context, ref Ref) (string, string, error) {
	unlock, err := s.lockContext(ctx, ref.Name)
	if err != nil {
		return "", "", err
	}
	defer unlock()
	return s.resolve(ref)
}

func (s Store) resolve(ref Ref) (string, string, error) {
	digest, err := s.readTag(ref.Name, ref.Tag)
	if err != nil {
		return "", "", err
	}
	path := s.refPath(ref.Name, digest)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("%w: record of %s is missing", ErrNotFound, ref)
		}
		return "", "", err
	}
	return digest, path, nil
}

func (s Store) Open(ref Ref) (archive.Image, error) {
	return s.openContext(context.Background(), ref)
}
func (s Store) openContext(ctx context.Context, ref Ref) (archive.Image, error) {
	d, _, err := s.ResolveContext(ctx, ref)
	if err != nil {
		return archive.Image{}, err
	}
	img, err := s.OpenDigest(ref.Name, d)
	img.Manifest.Tag = ref.Tag
	return img, err
}

func (s Store) listManifest(name, digest string) (archive.Manifest, error) {
	ts, err := os.ReadFile(s.refPath(name, digest))
	return archive.Manifest{Name: name, Digest: digest, BuiltAt: string(ts)}, err
}

// List returns one entry per tag, sorted by name and tag. It reads only
// manifest.json, once per archive, and does not validate the archive; Open
// does. A tag whose manifest cannot be read is skipped.
func (s Store) List() ([]Entry, error) {
	dirs, err := os.ReadDir(filepath.Join(s.Dir, "names"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, d := range dirs {
		name, err := url.PathUnescape(d.Name())
		if err != nil || !d.IsDir() || CheckExistingName(name) != nil {
			continue
		}
		entries, err := s.listName(name)
		if err != nil {
			return nil, err
		}
		out = append(out, entries...)
	}
	return out, nil
}

func (s Store) listName(name string) ([]Entry, error) {
	unlock, err := s.lock(name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	tags, err := s.tags(name)
	if err != nil {
		return nil, err
	}
	manifests := map[string]*archive.Manifest{}
	var out []Entry
	for _, tag := range tags {
		digest, err := s.readTag(name, tag)
		if err != nil {
			continue
		}
		man, seen := manifests[digest]
		if !seen {
			if m, err := s.listManifest(name, digest); err == nil {
				man = &m
			}
			manifests[digest] = man
		}
		if man == nil {
			continue
		}
		out = append(out, Entry{Name: name, Tag: tag, Digest: digest, BuiltAt: man.BuiltAt})
	}
	return out, nil
}

// Remove drops a tag, and the archive it pointed at when no other tag of the
// image points there. When nothing is left of the image its directory goes.
func (s Store) Remove(ref Ref) error {
	if err := CheckExistingName(ref.Name); err != nil {
		return err
	}
	if err := CheckTag(ref.Tag); err != nil {
		return err
	}
	if _, err := os.Stat(s.nameDir(ref.Name)); errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, ref)
	}
	unlock, err := s.lock(ref.Name)
	if err != nil {
		return err
	}
	defer unlock()
	if s.protected(ref.Name) {
		return fmt.Errorf("image %s is managed by tariboyd", ref)
	}
	defer s.prune(ref.Name)
	digest, err := s.readTag(ref.Name, ref.Tag)
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(s.tagsDir(ref.Name), ref.Tag)); err != nil {
		return err
	}
	tags, err := s.tags(ref.Name)
	if err != nil {
		return err
	}
	for _, tag := range tags {
		if other, err := s.readTag(ref.Name, tag); err == nil && other == digest {
			return nil
		}
	}
	if err := os.Remove(s.refPath(ref.Name, digest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// prune removes the directories of name when no tag and no archive is left.
func (s Store) prune(name string) {
	if tags, _ := s.tags(name); len(tags) > 0 {
		return
	}
	if refs, _ := os.ReadDir(s.refsDir(name)); len(refs) > 0 {
		return
	}
	_ = os.RemoveAll(s.nameDir(name))
}

type sourceRecord struct {
	Fingerprint string `json:"fingerprint"`
	Digest      string `json:"digest"`
	// Source is the directory of the last build; absent in records written
	// before it was kept.
	Source string `json:"source,omitempty"`
}

func (s Store) readRecord(name string) (sourceRecord, bool) {
	if CheckName(name) != nil {
		return sourceRecord{}, false
	}
	data, err := os.ReadFile(filepath.Join(s.nameDir(name), sourceFile))
	if err != nil {
		return sourceRecord{}, false
	}
	var rec sourceRecord
	if json.Unmarshal(data, &rec) != nil || rec.Fingerprint == "" {
		return sourceRecord{}, false
	}
	return rec, true
}

func (s Store) writeRecord(name string, rec sourceRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(s.nameDir(name), sourceFile), append(data, '\n'))
}

// Fingerprint returns the source fingerprint and digest of the last build.
func (s Store) Fingerprint(name string) (fingerprint, digest string, ok bool) {
	rec, ok := s.readRecord(name)
	return rec.Fingerprint, rec.Digest, ok
}

// SetFingerprint records the fingerprint of the last build of name. The
// recorded source directory is kept.
func (s Store) SetFingerprint(name, fingerprint, digest string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if err := paths.CheckImagesDir(s.Dir); err != nil {
		return err
	}
	old, _ := s.readRecord(name)
	return s.writeRecord(name, sourceRecord{Fingerprint: fingerprint, Digest: digest, Source: old.Source})
}

// SourceDir returns the source directory of the last build of name.
func (s Store) SourceDir(name string) (string, bool) {
	rec, ok := s.readRecord(name)
	return rec.Source, ok && rec.Source != ""
}

// SetSourceDir records the source directory of the last build of name. It
// does nothing when name has no build record.
func (s Store) SetSourceDir(name, dir, digest string) error {
	unlock, err := s.lock(name)
	if err != nil {
		return err
	}
	defer unlock()
	rec, ok := s.readRecord(name)
	if !ok || rec.Digest != digest || rec.Source == dir {
		return nil
	}
	rec.Source = dir
	return s.writeRecord(name, rec)
}

// Pruned names one archive PruneAllUntagged removed.
type Pruned struct {
	Name   string
	Digest string
}

// PruneUntagged removes the archives of name that no tag points at and
// returns their digests, sorted. Files that are not archives, such as the
// temporary files of a write in progress, are left alone.
func (s Store) PruneUntagged(name string) ([]string, error) {
	if err := CheckExistingName(name); err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.nameDir(name)); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	unlock, err := s.lock(name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if s.protected(name) {
		return nil, nil
	}
	defer s.prune(name)
	tags, err := s.tags(name)
	if err != nil {
		return nil, err
	}
	tagged := map[string]bool{}
	for _, tag := range tags {
		digest, err := s.readTag(name, tag)
		if err != nil {
			// A tag that cannot be read might point anywhere: keep everything.
			return nil, fmt.Errorf("prune %s: %w", name, err)
		}
		tagged[digest] = true
	}
	refs, err := os.ReadDir(s.refsDir(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, e := range refs {
		digest, ok := strings.CutSuffix(e.Name(), refSuffix)
		if !ok || !e.Type().IsRegular() || !digestPattern.MatchString(digest) || tagged[digest] {
			continue
		}
		if err := os.Remove(s.refPath(name, digest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, err
		}
		removed = append(removed, digest)
	}
	return removed, nil
}

// PruneAllUntagged runs PruneUntagged for every image name.
func (s Store) PruneAllUntagged() ([]Pruned, error) {
	dirs, err := os.ReadDir(filepath.Join(s.Dir, "names"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Pruned
	for _, d := range dirs {
		name, err := url.PathUnescape(d.Name())
		if err != nil || !d.IsDir() || CheckExistingName(name) != nil {
			continue
		}
		digests, err := s.PruneUntagged(name)
		for _, digest := range digests {
			out = append(out, Pruned{Name: name, Digest: digest})
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// Only tariboyd knows which archives are pinned by active or pending agents.
func (s Store) protected(name string) bool {
	if name == "bare" {
		return true
	}
	_, err := os.Lstat(filepath.Join(filepath.Dir(s.Dir), "core.db"))
	return !errors.Is(err, fs.ErrNotExist)
}

func (s Store) BuildSource(name, digest string) string {
	rec, ok := s.readRecord(name)
	if !ok || rec.Digest != digest {
		return ""
	}
	return rec.Source
}
