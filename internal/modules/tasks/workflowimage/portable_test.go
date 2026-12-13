package workflowimage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/workflowproto/workflowarchive"
)

func exportArchive(t *testing.T, r *Registry, name, tag string) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := r.Store.Export(&buf, name, tag); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func importArchive(r *Registry, archive []byte, staging string) (Manifest, bool, error) {
	return r.Import(context.Background(), bytes.NewReader(archive), int64(len(archive)), staging, t0)
}

func TestExportImportRoundTrip(t *testing.T) {
	src, _ := newRegistry(t)
	want, _, err := src.Publish(writeSource(t, "1.0.0"), t0)
	if err != nil {
		t.Fatal(err)
	}
	archive := exportArchive(t, src, "demo", "1.0.0")

	dst, _ := newRegistry(t)
	staging := filepath.Join(t.TempDir(), "imports")
	got, created, err := importArchive(dst, archive, staging)
	if err != nil {
		t.Fatal(err)
	}
	if !created || got.Digest != want.Digest || got.Version != "1.0.0" {
		t.Fatalf("import = %s %s created=%v; want %s created", got.Version, got.Digest, created, want.Digest)
	}
	if !reflect.DeepEqual(got.Files, want.Files) {
		t.Fatalf("files = %+v; want %+v", got.Files, want.Files)
	}
	tags, err := dst.Store.Tags("demo", want.Digest)
	if err != nil || !reflect.DeepEqual(tags, []string{"1.0.0", "latest"}) {
		t.Fatalf("tags = %v, %v", tags, err)
	}
	if _, err := dst.Get(want.Digest); err != nil {
		t.Fatalf("row missing: %v", err)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
		t.Fatalf("staging left behind: %v, %v", entries, err)
	}

	if _, created, err := importArchive(dst, archive, staging); err != nil || created {
		t.Fatalf("second import created=%v err=%v; want existing", created, err)
	}
}

func TestExportByDigestAndUnknown(t *testing.T) {
	r, _ := newRegistry(t)
	m, _, err := r.Publish(writeSource(t, "1.0.0"), t0)
	if err != nil {
		t.Fatal(err)
	}
	exportArchive(t, r, "demo", m.Digest)
	if _, err := r.Store.Export(&bytes.Buffer{}, "demo", "9.9.9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v; want ErrNotFound", err)
	}
}

func TestImportRefusesDigestMismatch(t *testing.T) {
	src, _ := newRegistry(t)
	m, _, err := src.Publish(writeSource(t, "1.0.0"), t0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	meta := archiveMetadata{Name: m.Name, Version: m.Version, Digest: "0000000000000000000000000000000000000000000000000000000000000000", Executable: []string{"scripts/check.sh"}}
	if err := writeArchive(&buf, src.Store.ContentDir(m.Name, m.Digest), m.Files, meta); err != nil {
		t.Fatal(err)
	}
	dst, db := newRegistry(t)
	if _, _, err := importArchive(dst, buf.Bytes(), filepath.Join(t.TempDir(), "imports")); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("err = %v; want ErrDigestMismatch", err)
	}
	noRefs(t, dst.Store)
	if n := rowCount(t, db); n != 0 {
		t.Fatalf("rows = %d", n)
	}
}

func TestImportLosingExecutableBitIsMismatch(t *testing.T) {
	src, _ := newRegistry(t)
	m, _, err := src.Publish(writeSource(t, "1.0.0"), t0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	meta := archiveMetadata{Name: m.Name, Version: m.Version, Digest: m.Digest}
	if err := writeArchive(&buf, src.Store.ContentDir(m.Name, m.Digest), m.Files, meta); err != nil {
		t.Fatal(err)
	}
	dst, _ := newRegistry(t)
	_, _, err = importArchive(dst, buf.Bytes(), filepath.Join(t.TempDir(), "imports"))
	if err == nil {
		t.Fatal("import accepted an archive without the script's executable bit")
	}
	noRefs(t, dst.Store)
}

func TestImportRefusesPublishedVersionWithOtherContent(t *testing.T) {
	src, _ := newRegistry(t)
	if _, _, err := src.Publish(writeSource(t, "1.0.0"), t0); err != nil {
		t.Fatal(err)
	}
	archive := exportArchive(t, src, "demo", "1.0.0")
	dst, _ := newRegistry(t)
	other := writeSource(t, "1.0.0")
	put(t, other.Dir, "statuses/work.md", "different\n", 0o644)
	if _, _, err := dst.Publish(other, t0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := importArchive(dst, archive, filepath.Join(t.TempDir(), "imports")); !errors.Is(err, ErrVersionPublished) {
		t.Fatalf("err = %v; want ErrVersionPublished", err)
	}
}

func TestImportRefusesOtherArchives(t *testing.T) {
	dst, _ := newRegistry(t)
	staging := filepath.Join(t.TempDir(), "imports")
	if _, _, err := importArchive(dst, []byte("not a gzip"), staging); !errors.Is(err, ErrBadArchive) {
		t.Fatalf("err = %v; want ErrBadArchive", err)
	}
	// A valid portable archive of another kind.
	src, _ := newRegistry(t)
	m, _, err := src.Publish(writeSource(t, "1.0.0"), t0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	raw, _ := json.Marshal(archiveMetadata{Name: m.Name, Version: m.Version, Digest: m.Digest})
	if err := workflowarchive.WritePortable(&buf, src.Store.ContentDir(m.Name, m.Digest), m.Files, "image-artifact", raw); err != nil {
		t.Fatal(err)
	}
	if _, _, err := importArchive(dst, buf.Bytes(), staging); !errors.Is(err, ErrBadArchive) {
		t.Fatalf("err = %v; want ErrBadArchive", err)
	}
	if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
		t.Fatalf("staging left behind: %v, %v", entries, err)
	}
	noRefs(t, dst.Store)
}

func TestVerifyArchiveParity(t *testing.T) {
	t.Parallel()
	r, _ := newRegistry(t)
	src := writeSource(t, "1.0.0")
	m, _, err := r.Publish(src, t0)
	if err != nil {
		t.Fatal(err)
	}
	staging := t.TempDir()
	checkEmpty := func(t *testing.T) {
		t.Helper()
		if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
			t.Fatalf("staging left behind: %v, %v", entries, err)
		}
	}
	archive := exportArchive(t, r, m.Name, m.Version)
	got, err := workflowarchive.VerifyArchive(bytes.NewReader(archive), int64(len(archive)), staging)
	if err != nil || got != (ArchiveInfo{Name: m.Name, Version: m.Version, Digest: m.Digest}) {
		t.Fatalf("verified = %+v, %v, want %s %s %s", got, err, m.Name, m.Version, m.Digest)
	}
	checkEmpty(t)

	dst, _ := newRegistry(t)
	// These cases share the staging directory and destination registry.
	reject := func(name string, data []byte, want error, detail, wantCode string) {
		t.Run(name, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if !errors.Is(err, want) || !strings.Contains(err.Error(), detail) {
					t.Fatalf("error = %v, want %v containing %q", err, want, detail)
				}
				if wantCode != "" {
					var invalid *InvalidError
					if !errors.As(err, &invalid) || len(invalid.Errors) == 0 || invalid.Errors[0].Code != wantCode {
						t.Fatalf("InvalidError = %+v, want code %q", invalid, wantCode)
					}
				}
				checkEmpty(t)
			}
			_, err := workflowarchive.VerifyArchive(bytes.NewReader(data), int64(len(data)), staging)
			check(err)
			_, _, err = importArchive(dst, data, staging)
			check(err)
			noRefs(t, dst.Store)
		})
	}
	meta := archiveMetadata{Name: m.Name, Version: m.Version, Digest: m.Digest, Executable: []string{"scripts/check.sh"}}
	pack := func(kind string, metadata any, extra ...FileEntry) []byte {
		t.Helper()
		var buf bytes.Buffer
		raw, err := json.Marshal(metadata)
		if err != nil {
			t.Fatal(err)
		}
		if err := workflowarchive.WritePortable(&buf, src.Dir, append(m.Files, extra...), kind, raw); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	bad := meta
	bad.Digest = strings.Repeat("0", 64)
	reject("false digest", pack("workflow-image", bad), ErrDigestMismatch, m.Digest, "")
	bad = meta
	bad.Executable = nil
	reject("lost executable", pack("workflow-image", bad), ErrInvalid, "check.sh", "script_not_executable")
	bad.Executable = []string{"absent.sh"}
	reject("unlisted executable", pack("workflow-image", bad), ErrBadArchive, "absent.sh", "")
	reject("wrong kind", pack("image-artifact", meta), ErrBadArchive, "archive kind", "")
	unknown := struct {
		archiveMetadata
		Extra bool
	}{meta, true}
	reject("unknown metadata field", pack("workflow-image", unknown), ErrBadArchive, "invalid metadata", "")
	extra := func(path, content string) FileEntry {
		put(t, src.Dir, path, content, 0o600)
		return FileEntry{Path: path, Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
	}
	reject("invalid role", pack("workflow-image", meta, extra("ROLE.md", "\xff")), ErrInvalid, "ROLE.md", "")
	reject("oversize", pack("workflow-image", meta, extra("big.bin", strings.Repeat("a", (4<<20)+1))), ErrInvalid, "big.bin", "")
	reject("traversal", unsafeArchive(t, tar.Header{Name: "../outside", Typeflag: tar.TypeReg}), ErrBadArchive, "invalid path", "")
	reject("symlink", unsafeArchive(t, tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "target"}), ErrBadArchive, "unsupported entry type", "")
}

func unsafeArchive(t *testing.T, header tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&header); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
