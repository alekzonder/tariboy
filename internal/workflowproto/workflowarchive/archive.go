// Package workflowarchive reads and writes portable workflow images and tag references.
package workflowarchive

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/internal/portablearchive"
	"github.com/alekzonder/tariboy/internal/safefs"
	"github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"
)

const Kind = "workflow-image"

// Metadata records the digest and the executable paths because the portable
// archive format omits permission bits.
type Metadata struct {
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Digest     string   `json:"digest"`
	Executable []string `json:"executable"`
}

// ArchiveInfo is what VerifyArchive proves about a workflow image archive.
type ArchiveInfo struct {
	Name    string
	Version string
	Digest  string
}

// WritePortable writes files in the supplied order with their recorded checksums.
func WritePortable(w io.Writer, root string, files []FileEntry, kind string, meta json.RawMessage) error {
	list := make([]portablearchive.File, len(files))
	paths := make([]string, len(files))
	for i, f := range files {
		list[i] = portablearchive.File{Path: f.Path, SHA256: f.SHA256, Size: f.Size}
		paths[i] = f.Path
	}
	return portablearchive.Write(w, root, portablearchive.Manifest{
		Format: "tariboy-portable", Version: 1, Kind: kind, Files: list, Metadata: meta,
	}, paths)
}

// VerifyArchive checks the source and digest without publishing the workflow.
// It always removes the staged copy.
func VerifyArchive(archive io.Reader, size int64, stagingRoot string) (ArchiveInfo, error) {
	src, meta, cleanup, err := StageArchive(archive, size, stagingRoot, "verify-")
	if err != nil {
		return ArchiveInfo{}, err
	}
	defer cleanup()
	_, entries, _, err := PrepareSource(src)
	if err != nil {
		return ArchiveInfo{}, err
	}
	if digest := ComputeDigest(entries); digest != meta.Digest {
		return ArchiveInfo{}, fmt.Errorf("%w: archive names %s, content is %s", ErrDigestMismatch, meta.Digest, digest)
	}
	return ArchiveInfo{Name: src.Name, Version: src.WorkflowVersion, Digest: meta.Digest}, nil
}

// StageArchive unpacks a workflow image archive into a new directory under
// stagingRoot, restores the executable bits it lists and parses its
// Workflowfile. On success, the caller must run cleanup after using the source.
func StageArchive(archive io.Reader, size int64, stagingRoot, prefix string) (*workflowfile.File, Metadata, func(), error) {
	if err := os.MkdirAll(stagingRoot, 0o700); err != nil {
		return nil, Metadata{}, nil, err
	}
	tmp, err := os.MkdirTemp(stagingRoot, prefix)
	if err != nil {
		return nil, Metadata{}, nil, err
	}
	src, meta, err := stageInto(archive, size, filepath.Join(tmp, "source"))
	if err != nil {
		os.RemoveAll(tmp)
		return nil, Metadata{}, nil, err
	}
	return src, meta, func() { os.RemoveAll(tmp) }, nil
}

func stageInto(archive io.Reader, size int64, dir string) (*workflowfile.File, Metadata, error) {
	pm, err := portablearchive.Stage(archive, size, dir, portablearchive.DefaultLimits())
	if err != nil {
		return nil, Metadata{}, fmt.Errorf("%w: %v", ErrBadArchive, err)
	}
	if pm.Kind != Kind {
		return nil, Metadata{}, fmt.Errorf("%w: archive kind is %q", ErrBadArchive, pm.Kind)
	}
	var meta Metadata
	if err := safefs.DecodeStrictJSON(bytes.NewReader(pm.Metadata), &meta); err != nil || !IsDigest(meta.Digest) {
		return nil, Metadata{}, fmt.Errorf("%w: invalid metadata", ErrBadArchive)
	}
	listed := make(map[string]bool, len(pm.Files))
	for _, f := range pm.Files {
		listed[f.Path] = true
	}
	for _, p := range meta.Executable {
		// Stage checked every listed path, so a listed one is safe to join.
		if !listed[p] {
			return nil, Metadata{}, fmt.Errorf("%w: executable %q is not in the archive", ErrBadArchive, p)
		}
		if err := os.Chmod(filepath.Join(dir, filepath.FromSlash(p)), 0o700); err != nil {
			return nil, Metadata{}, err
		}
	}
	src, err := workflowfile.Parse(dir)
	if err != nil {
		return nil, Metadata{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return src, meta, nil
}
