package workflowarchive

import (
	"errors"
	"fmt"

	"github.com/alekzonder/tariboy/internal/refstore"
)

var ErrNotFound = errors.New("workflow image not found")

// IsDigest reports whether s is a lowercase SHA-256 digest.
func IsDigest(s string) bool { return refstore.IsID(s) }

// Refs handles workflow image tags. The caller owns content and serializes writes.
type Refs struct{ store refstore.Store }

func NewRefs(dir string) Refs { return Refs{store: refstore.Store{Dir: dir}} }

func (r Refs) RefsDir(name string) string         { return r.store.RefsDir(name) }
func (r Refs) TagsDir(name string) string         { return r.store.TagsDir(name) }
func (r Refs) TagPath(name, tag string) string    { return r.store.TagPath(name, tag) }
func (r Refs) List() ([]string, error)            { return r.store.List() }
func (r Refs) Tags(name string) ([]string, error) { return r.store.Tags(name) }
func (r Refs) RemoveTag(name, tag string) error   { return r.store.RemoveTag(name, tag) }
func (r Refs) WriteTag(name, tag, digest string) error {
	return r.store.WriteTag(name, tag, digest)
}

// ReadTag returns the digest a tag names, or ErrNotFound. A name or tag that
// cannot be a path component cannot exist and reads as not found.
func (r Refs) ReadTag(name, tag string) (string, error) {
	digest, err := r.store.Resolve(name, tag)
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
