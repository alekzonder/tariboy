// Package image builds, stores and inspects agent images (spec §8).
package image

import (
	"errors"
	"fmt"

	"github.com/alekzonder/tariboy/internal/imageref"
)

// ErrReserved marks the refs the daemon seeds itself; public authoring cannot
// replace or remove them.
var ErrReserved = errors.New("image ref is daemon-managed")

type Ref = imageref.Ref

func ParseRef(s string) (Ref, error) { return imageref.ParseRef(s) }

// BareRef is the built-in instructions-free image the daemon seeds at startup
// (spec: docs/superpowers/specs/2026-07-22-terminals-simple-ui-design.md §1).
var BareRef = Ref{Name: "bare", Tag: "latest"}

// IsReserved reports refs owned by daemon startup rather than public image
// authoring. Every other ref is ordinary and can be rebuilt at any time; basic
// is a Store image the daemon builds on first run, not a seeded one.
func IsReserved(r Ref) bool {
	return r.Name == "bare" && r.Tag == "latest"
}

// ErrDuplicateTag and ErrTagReserved classify BuildRefs input so callers can
// map them onto their own error surfaces.
var (
	ErrDuplicateTag = errors.New("duplicate image tag")
	ErrTagReserved  = errors.New("image ref is managed by tariboyd")
)

// BuildRefs resolves the tags that one build publishes. No requested tag means
// the declared image_version plus latest. Every build path — the operator CLI
// and the agent tool alike — uses this one rule, and every returned ref points
// at the same content.
func BuildRefs(name string, tags []string, imageVersion string) ([]Ref, bool, error) {
	defaultTags := len(tags) == 0
	if defaultTags {
		if imageVersion == "" {
			imageVersion = "latest"
		}
		tags = []string{imageVersion}
		if imageVersion != "latest" {
			tags = append(tags, "latest")
		}
	}
	refs := make([]Ref, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		ref, err := ParseRef(name + ":" + tag)
		if err != nil {
			return nil, defaultTags, err
		}
		if seen[ref.String()] {
			return nil, defaultTags, fmt.Errorf("%w %s", ErrDuplicateTag, tag)
		}
		if IsReserved(ref) {
			return nil, defaultTags, fmt.Errorf("%w: %s", ErrTagReserved, ref.String())
		}
		seen[ref.String()] = true
		refs = append(refs, ref)
	}
	return refs, defaultTags, nil
}
