package workflowimage

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
)

type archiveMetadata = workflowarchive.Metadata
type ArchiveInfo = workflowarchive.ArchiveInfo

// Export writes the stored files of the image a tag or digest names as a
// portable archive of kind "workflow-image".
func (s *Store) Export(w io.Writer, name, tagOrDigest string) (Manifest, error) {
	m, err := s.Inspect(name, tagOrDigest)
	if err != nil {
		return Manifest{}, err
	}
	meta := archiveMetadata{Name: m.Name, Version: m.Version, Digest: m.Digest, Executable: []string{}}
	for _, f := range m.Files {
		if f.Executable {
			meta.Executable = append(meta.Executable, f.Path)
		}
	}
	return m, writeArchive(w, s.ContentDir(m.Name, m.Digest), m.Files, meta)
}

func writeArchive(w io.Writer, root string, files []FileEntry, meta archiveMetadata) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return workflowarchive.WritePortable(w, root, files, workflowarchive.Kind, raw)
}

// Import stages an archive written by Export under stagingRoot and publishes
// it like a build: the version tag and "latest" point at it. Content whose
// digest differs from the one the archive names is refused before anything is
// written. The staged copy is always removed.
func (r *Registry) Import(ctx context.Context, archive io.Reader, size int64, stagingRoot string, now time.Time) (Manifest, bool, error) {
	src, meta, cleanup, err := workflowarchive.StageArchive(archive, size, stagingRoot, "import-")
	if err != nil {
		return Manifest{}, false, err
	}
	defer cleanup()
	return r.publishAndNotify(ctx, src, meta.Digest, now, nil)
}

// VerifyArchive verifies a workflow image without publishing it.
func VerifyArchive(archive io.Reader, size int64, stagingRoot string) (ArchiveInfo, error) {
	return workflowarchive.VerifyArchive(archive, size, stagingRoot)
}
