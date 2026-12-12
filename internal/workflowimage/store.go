package workflowimage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/refstore"
	"github.com/alekzonder/tariboy/internal/rolefile"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/tidy"
	"github.com/alekzonder/tariboy/internal/workflowfile"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
)

const (
	latestTag    = "latest"
	manifestName = workflowarchive.ManifestName
	tmpPrefix    = ".tmp-"
)

// IsDigest reports whether s has the form of an image digest.
func IsDigest(s string) bool { return refstore.IsID(s) }

// mu serializes publication and removal across every Store in the process.
var mu sync.Mutex

// beforeTagWrite runs before moveTags writes each tag. Tests replace it to
// inject failures between tag writes.
var beforeTagWrite = func(tag string) {}

// Store is the on-disk store of workflow images. Dir is <base-dir>/workflows.
//
//	<Dir>/<name>/refs/<digest>/  copied source tree plus manifest.json
//	<Dir>/<name>/tags/<tag>      file holding the digest
type Store struct{ Dir string }

// Listing is a manifest together with the tag that names it.
type Listing struct {
	Manifest
	Tag string
}

func checkName(kind, v string) error { return workflowarchive.CheckName(kind, v) }

// refs is the shared name and tag layer under Dir. The unpacked tree kept at
// refs/<digest>/ is this package's own.
func (s *Store) refs() refstore.Store { return refstore.Store{Dir: s.Dir} }

// ContentDir returns the absolute path of the unpacked tree, or "" when name
// or digest is not a valid path component.
func (s *Store) ContentDir(name, digest string) string {
	if checkName("name", name) != nil || !IsDigest(digest) {
		return ""
	}
	p := filepath.Join(s.refs().RefsDir(name), digest)
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// FilePath returns the absolute path of a file inside the unpacked tree. It
// refuses a path that is absolute or leaves the tree, and a file that is not
// there.
func (s *Store) FilePath(name, digest, rel string) (string, error) {
	root := s.ContentDir(name, digest)
	if root == "" {
		return "", fmt.Errorf("%w: invalid image reference %q %q", ErrInvalid, name, digest)
	}
	if rel == "" || !filepath.IsLocal(rel) || strings.Contains(rel, "\\") {
		return "", fmt.Errorf("%w: path %q is outside the image", ErrInvalid, rel)
	}
	p := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: file %q", ErrNotFound, rel)
	}
	return p, nil
}

// Publish validates src, copies the whole source directory, and points the
// version tag and "latest" at it. The digest covers every file's path,
// executable bit, and content, Workflowfile.yaml included, and nothing else.
// A version whose stored content differs is refused, whether or not its tag
// still exists. The bool reports whether the content was new.
func (s *Store) Publish(src *workflowfile.File, now time.Time) (Manifest, bool, error) {
	mu.Lock()
	defer mu.Unlock()
	return s.publishLocked(src, "", now, nil)
}

// Validate runs every check Publish makes before it writes anything: the
// manifest validation, then the source scan. A source the scan refuses is
// reported as one source_invalid error. It reads src.Dir and writes nothing.
func Validate(src *workflowfile.File) []workflowfile.ValidationError {
	_, _, _, err := workflowarchive.PrepareSource(src)
	var invalid *InvalidError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &invalid):
		return invalid.Errors
	default:
		return []workflowfile.ValidationError{{Code: "source_invalid", Path: "source", Message: err.Error()}}
	}
}

// addRole writes role into the stored manifest of content published before
// ROLE.md was read. The digest covers only the files, so it does not change.
// The read-only modes of the content directory and manifest are restored.
func (s *Store) addRole(m Manifest, role *rolefile.Role) (Manifest, error) {
	if m.Role != nil || role == nil {
		return m, nil
	}
	m.Role = role
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Manifest{}, err
	}
	dir := s.ContentDir(m.Name, m.Digest)
	if err := os.Chmod(dir, 0o700); err != nil {
		return Manifest{}, err
	}
	defer os.Chmod(dir, 0o500)
	tmp, err := os.CreateTemp(dir, "."+manifestName+tmpPrefix)
	if err != nil {
		return Manifest{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return Manifest{}, err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return Manifest{}, err
	}
	if err := tmp.Close(); err != nil {
		return Manifest{}, err
	}
	if err := os.Chmod(tmp.Name(), 0o400); err != nil {
		return Manifest{}, err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, manifestName)); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// publishLocked is Publish for a caller that already holds mu. A non-empty
// want refuses a source whose digest differs, before anything is written.
func (s *Store) publishLocked(src *workflowfile.File, want string, now time.Time, check func() error) (Manifest, bool, error) {
	files, entries, role, err := workflowarchive.PrepareSource(src)
	if err != nil {
		return Manifest{}, false, err
	}
	if check != nil {
		if err := check(); err != nil {
			return Manifest{}, false, err
		}
	}
	digest := workflowarchive.ComputeDigest(entries)
	if want != "" && digest != want {
		return Manifest{}, false, fmt.Errorf("%w: archive names %s, content is %s", ErrDigestMismatch, want, digest)
	}

	name, version := src.Name, src.WorkflowVersion
	prev, err := s.readTag(name, version)
	switch {
	case err == nil && prev == digest:
		m, err := s.readManifest(name, digest)
		if err != nil {
			return Manifest{}, false, err
		}
		m, err = s.addRole(m, role)
		return m, false, err
	case err == nil:
		return Manifest{}, false, fmt.Errorf("%w: %s %s is %s", ErrVersionPublished, name, version, prev)
	case !errors.Is(err, ErrNotFound):
		return Manifest{}, false, err
	}
	// The version tag can be gone while another tag still holds content of
	// that version; the version stays taken until that content is deleted.
	if other, err := s.storedVersionDigest(name, version, digest); err != nil {
		return Manifest{}, false, err
	} else if other != "" {
		return Manifest{}, false, fmt.Errorf("%w: %s %s is %s", ErrVersionPublished, name, version, other)
	}

	var m Manifest
	created := false
	if _, statErr := os.Stat(s.ContentDir(name, digest)); statErr == nil {
		if m, err = s.readManifest(name, digest); err != nil {
			return Manifest{}, false, err
		}
		if m, err = s.addRole(m, role); err != nil {
			return Manifest{}, false, err
		}
	} else if errors.Is(statErr, fs.ErrNotExist) {
		def := *src
		def.Dir = "" // the stored definition does not carry the source path
		m = Manifest{
			SchemaVersion: src.SchemaVersion,
			Name:          name,
			Version:       version,
			Digest:        digest,
			BuiltAt:       store.FormatTime(now),
			Definition:    def,
			Files:         entries,
			Role:          role,
		}
		if err := s.install(m, files); err != nil {
			return Manifest{}, false, err
		}
		created = true
	} else {
		return Manifest{}, false, statErr
	}

	if err := s.moveTags(name, digest, version, latestTag); err != nil {
		// Delete new content only when the tags are back as they were; a tag
		// that could not be restored still names it.
		if created && !errors.Is(err, errRestoreTags) {
			if rmErr := removeAll(s.ContentDir(name, digest)); rmErr != nil {
				err = errors.Join(err, fmt.Errorf("remove new content: %w", rmErr))
			}
		}
		return Manifest{}, false, err
	}
	return m, created, nil
}

// storedVersionDigest returns the digest of stored content of name that has
// version but is not digest, or "" when there is none. It reads every
// refs/<digest>/manifest.json, whether or not a tag names it.
func (s *Store) storedVersionDigest(name, version, digest string) (string, error) {
	refs, err := os.ReadDir(s.refs().RefsDir(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, ref := range refs {
		if !ref.IsDir() || !IsDigest(ref.Name()) || ref.Name() == digest {
			continue
		}
		m, err := s.readManifest(name, ref.Name())
		if err != nil {
			return "", err
		}
		if m.Version == version {
			return ref.Name(), nil
		}
	}
	return "", nil
}

// install writes the tree into a temporary sibling directory, makes it
// read-only, and renames it into place.
func (s *Store) install(m Manifest, files []workflowarchive.SourceFile) (err error) {
	refs := s.refs().RefsDir(m.Name)
	if err := os.MkdirAll(refs, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(refs, tmpPrefix)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			removeAll(tmp)
		}
	}()
	dirs := map[string]bool{tmp: true}
	modes := map[string]fs.FileMode{}
	write := func(rel string, content []byte, mode fs.FileMode) error {
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		for d := filepath.Dir(p); !dirs[d]; d = filepath.Dir(d) {
			dirs[d] = true
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, content, 0o600); err != nil {
			return err
		}
		modes[p] = mode
		return nil
	}
	for _, f := range files {
		mode := fs.FileMode(0o400)
		if f.Executable {
			mode = 0o500
		}
		if err := write(f.Path, f.Content, mode); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := write(manifestName, append(data, '\n'), 0o400); err != nil {
		return err
	}
	for p, mode := range modes {
		if err := os.Chmod(p, mode); err != nil {
			return err
		}
	}
	// Deepest directories first, so a parent is still writable while its
	// children change.
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	for _, d := range list {
		if err := os.Chmod(d, 0o500); err != nil {
			return err
		}
	}
	return os.Rename(tmp, s.ContentDir(m.Name, m.Digest))
}

// errRestoreTags marks a moveTags failure whose rollback also failed, so some
// tags may still name the new digest.
var errRestoreTags = errors.New("restore tags")

// moveTags points every tag at digest. If one fails it puts the earlier tags
// back as they were; when that also fails the error matches errRestoreTags.
func (s *Store) moveTags(name, digest string, tags ...string) error {
	var done []tagState
	for _, tag := range tags {
		beforeTagWrite(tag)
		old, err := s.readTag(name, tag)
		had := err == nil
		if err == nil || errors.Is(err, ErrNotFound) {
			err = s.writeTag(name, tag, digest)
		}
		if err != nil {
			if rerr := s.restoreTags(name, done); rerr != nil {
				err = errors.Join(err, fmt.Errorf("%w: %w", errRestoreTags, rerr))
			}
			return err
		}
		done = append(done, tagState{tag, old, had})
	}
	return nil
}

type tagState struct {
	tag    string
	digest string
	had    bool
}

func (s *Store) restoreTags(name string, states []tagState) error {
	var errs []error
	for _, st := range states {
		if st.had {
			errs = append(errs, s.writeTag(name, st.tag, st.digest))
		} else if err := s.refs().RemoveTag(name, st.tag); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// writeTag points tag at digest through refstore's atomic, synced write.
func (s *Store) writeTag(name, tag, digest string) error {
	return s.refs().WriteTag(name, tag, digest)
}

// readTag returns the digest a tag names, or ErrNotFound. A name or tag that
// cannot be a path component cannot exist and reads as not found.
func (s *Store) readTag(name, tag string) (string, error) {
	digest, err := s.refs().Resolve(name, tag)
	var pointer *refstore.PointerError
	switch {
	case err == nil:
		return digest, nil
	case errors.Is(err, refstore.ErrNotFound), errors.Is(err, refstore.ErrInvalidName):
		return "", fmt.Errorf("%w: %s %s", ErrNotFound, name, tag)
	case errors.As(err, &pointer):
		return "", fmt.Errorf("tag %s of %s holds %q, not a digest", tag, name, pointer.Value)
	}
	return "", err
}

func (s *Store) readManifest(name, digest string) (Manifest, error) {
	data, err := os.ReadFile(filepath.Join(s.ContentDir(name, digest), manifestName))
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, fmt.Errorf("%w: %s %s", ErrNotFound, name, digest)
	}
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("read manifest of %s %s: %w", name, digest, err)
	}
	return m, nil
}

// Resolve maps a tag, or a full digest that exists for name, to a digest. An
// empty tag means "latest".
func (s *Store) Resolve(name, tag string) (string, error) {
	if err := checkName("name", name); err != nil {
		return "", err
	}
	if tag == "" {
		tag = latestTag
	}
	if err := checkName("tag", tag); err != nil {
		return "", err
	}
	digest, err := s.readTag(name, tag)
	if err == nil {
		return digest, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return "", err
	}
	if IsDigest(tag) {
		if info, statErr := os.Stat(s.ContentDir(name, tag)); statErr == nil && info.IsDir() {
			return tag, nil
		}
	}
	return "", err
}

// Inspect returns the manifest a tag or digest names.
func (s *Store) Inspect(name, tagOrDigest string) (Manifest, error) {
	digest, err := s.Resolve(name, tagOrDigest)
	if err != nil {
		return Manifest{}, err
	}
	return s.readManifest(name, digest)
}

// List returns one entry per name and tag, sorted by name and then tag.
func (s *Store) List() ([]Listing, error) {
	names, err := s.refs().List()
	if err != nil {
		return nil, err
	}
	var out []Listing
	for _, name := range names {
		tags, err := s.refs().Tags(name)
		if err != nil {
			return nil, err
		}
		for _, tag := range tags {
			digest, err := s.readTag(name, tag)
			if err != nil {
				return nil, err
			}
			m, err := s.readManifest(name, digest)
			if err != nil {
				return nil, err
			}
			out = append(out, Listing{Manifest: m, Tag: tag})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Tag < out[j].Tag
	})
	return out, nil
}

// Tags returns the tags of name that point at digest, sorted.
func (s *Store) Tags(name, digest string) ([]string, error) {
	if err := checkName("name", name); err != nil {
		return nil, err
	}
	names, err := s.refs().Tags(name)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, tag := range names {
		d, err := s.readTag(name, tag)
		if err != nil {
			return nil, err
		}
		if d == digest {
			out = append(out, tag)
		}
	}
	return out, nil
}

// RemoveTag deletes a tag. When no other tag names the same digest, the
// content is deleted too.
func (s *Store) RemoveTag(name, tag string) (string, bool, error) {
	if err := checkName("name", name); err != nil {
		return "", false, err
	}
	if err := checkName("tag", tag); err != nil {
		return "", false, err
	}
	mu.Lock()
	defer mu.Unlock()
	return s.removeTagLocked(name, tag)
}

// removeTagLocked is RemoveTag for a caller that already holds mu and has
// checked the names.
func (s *Store) removeTagLocked(name, tag string) (string, bool, error) {
	digest, err := s.readTag(name, tag)
	if err != nil {
		return "", false, err
	}
	if err := s.refs().RemoveTag(name, tag); err != nil {
		return "", false, err
	}
	rest, err := s.Tags(name, digest)
	if err != nil {
		return digest, false, err
	}
	if len(rest) > 0 {
		return digest, false, nil
	}
	if err := removeAll(s.ContentDir(name, digest)); err != nil {
		return digest, false, err
	}
	return digest, true, nil
}

// makeWritable restores owner write permission on a stored tree so it can be
// deleted.
func makeWritable(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error { // best effort: unreadable entries are skipped and removal reports the failure
		if d != nil && d.IsDir() {
			tidy.Log(nil, "make stored tree writable", os.Chmod(p, 0o700), "path", p)
		}
		return nil
	})
}

// removeAll deletes a stored tree, restoring write permission first.
func removeAll(path string) error {
	makeWritable(path)
	return os.RemoveAll(path)
}
