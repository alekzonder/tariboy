// Package workflowimage stores built workflow images: the Workflowfile.yaml
// source of a workflow plus its scripts and instructions, addressed by the
// SHA-256 digest of their content.
package workflowimage

import (
	"errors"

	"github.com/alekzonder/tariboy/internal/rolefile"
	"github.com/alekzonder/tariboy/internal/workflowfile"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
)

var (
	ErrNotFound         = errors.New("workflow image not found")
	ErrVersionPublished = errors.New("workflow version is already published with different content")
	// ErrInUse means a queue is bound to the image or a task, open or closed,
	// is pinned to it.
	ErrInUse = errors.New("workflow image is in use")

	ErrInvalid        = workflowarchive.ErrInvalid
	ErrDigestMismatch = workflowarchive.ErrDigestMismatch
	ErrBadArchive     = workflowarchive.ErrBadArchive
)

type InvalidError = workflowarchive.InvalidError
type FileEntry = workflowarchive.FileEntry

type Manifest struct {
	SchemaVersion int               `json:"schema_version"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Digest        string            `json:"digest"`   // lowercase hex SHA-256
	BuiltAt       string            `json:"built_at"` // RFC 3339, set at first publication
	Definition    workflowfile.File `json:"definition"`
	Files         []FileEntry       `json:"files"`
	// Role is ROLE.md from the source root. It is metadata only: the digest
	// covers ROLE.md as a file, and the text never enters a prompt.
	Role *rolefile.Role `json:"role,omitempty"`
}
