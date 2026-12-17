package daemon

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/refstore"
	"github.com/alekzonder/tariboy/internal/version"
)

func bareFixedClock() time.Time { return time.Date(2026, 7, 22, 0, 0, 0, 0, time.UTC) }

func TestEnsureBareSeedsImage(t *testing.T) {
	s := &image.Store{Dir: t.TempDir()}
	if err := ensureBare(s, bareFixedClock); err != nil {
		t.Fatal(err)
	}
	man, err := s.Inspect(image.BareRef)
	if err != nil {
		t.Fatal(err)
	}
	if man.SchemaVersion != 2 || man.Bare {
		t.Fatalf("manifest = %#v, want transparent schema v2", man)
	}
	if man.Name != "bare" || man.Tag != "latest" {
		t.Fatalf("ref = %s:%s, want bare:latest", man.Name, man.Tag)
	}
	if man.ImageVersion != version.Version || man.Digest == "" || man.Digest != man.ID {
		t.Fatalf("image_version=%q id=%q, want the daemon release %q", man.ImageVersion, man.Digest, version.Version)
	}
	if man.Harness.Type != "" || len(man.Env) != 0 || len(man.RequiresSecrets) != 0 || len(man.Capabilities) != 0 {
		t.Fatalf("bare carries runtime settings: %#v", man)
	}
	template, err := s.ReadTemplate(image.BareRef)
	if err != nil || len(template.Entries) != 0 {
		t.Fatalf("template=%#v err=%v", template, err)
	}
}

// TestEnsureBareIdempotent: one release builds one generation. A restart
// rewrites the same id instead of piling up archives.
func TestEnsureBareIdempotent(t *testing.T) {
	s := &image.Store{Dir: t.TempDir()}
	if err := ensureBare(s, bareFixedClock); err != nil {
		t.Fatal(err)
	}
	first, err := s.Inspect(image.BareRef)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureBare(s, func() time.Time { return bareFixedClock().Add(time.Hour) }); err != nil {
		t.Fatal(err)
	}
	second, err := s.Inspect(image.BareRef)
	if err != nil {
		t.Fatal(err)
	}
	if first.Digest == "" || first.Digest != second.Digest {
		t.Fatalf("digest changed: %q -> %q", first.Digest, second.Digest)
	}
	archives, err := filepath.Glob(filepath.Join(refstore.Store{Dir: s.Dir}.RefsDir(image.BareRef.Name), "*.tar.gz"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("archives = %v err=%v, want exactly one", archives, err)
	}
}

// TestEnsureBareReplacesLegacyV1 reproduces a store seeded before schema v2:
// bare:latest moves to the current release, and the legacy archive stays
// readable for agents pinned to it.
func TestEnsureBareReplacesLegacyV1(t *testing.T) {
	s := &image.Store{Dir: t.TempDir()}
	legacyID := installRawBare(t, s, `{"schema_version":1,"name":"bare","tag":"latest","bare":true,"capabilities":[],"layers":[]}`)
	if old, err := s.Inspect(image.BareRef); err != nil || old.SchemaVersion != 1 {
		t.Fatalf("legacy fixture = %#v err=%v", old, err)
	}

	if err := ensureBare(s, bareFixedClock); err != nil {
		t.Fatal(err)
	}
	man, err := s.Inspect(image.BareRef)
	if err != nil {
		t.Fatal(err)
	}
	if man.SchemaVersion != 2 || man.ImageVersion != version.Version || len(man.Capabilities) != 0 {
		t.Fatalf("manifest = %#v, want schema v2 of release %s without capabilities", man, version.Version)
	}
	if man.Digest == legacyID {
		t.Fatalf("bare:latest still points at the legacy archive %s", legacyID)
	}
	if pinned, err := s.InspectPinned(image.BareRef, legacyID); err != nil || pinned.SchemaVersion != 1 {
		t.Fatalf("pinned legacy = %#v err=%v, want it kept", pinned, err)
	}
}

// TestEnsureBareMovesPreviousRelease: a bare built by an earlier release is
// replaced by this release's generation, and the earlier one is kept.
func TestEnsureBareMovesPreviousRelease(t *testing.T) {
	s := &image.Store{Dir: t.TempDir()}
	previous, _, err := image.BuildV2Publish(&imagefile.V2{SchemaVersion: 2, ImageVersion: "0.0.1"}, imagefile.ResolveRoots{}, image.BareRef, s, bareFixedClock, nil, image.PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureBare(s, bareFixedClock); err != nil {
		t.Fatal(err)
	}
	man, err := s.Inspect(image.BareRef)
	if err != nil {
		t.Fatal(err)
	}
	if man.ImageVersion != version.Version || man.Digest == previous.Digest {
		t.Fatalf("bare:latest = %s, want release %s", man.Digest, version.Version)
	}
	if pinned, err := s.InspectPinned(image.BareRef, previous.Digest); err != nil || pinned.ImageVersion != "0.0.1" {
		t.Fatalf("pinned previous = %#v err=%v, want it kept", pinned, err)
	}
}

// installRawBare stores a hand-written v1 archive under its content digest and
// points bare:latest at it, the way an old daemon left it on disk.
func installRawBare(t *testing.T, s *image.Store, manifest string) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"manifest.json": manifest, "PROMPT.md": "", "PROMPT_TAIL.md": "", "BODY.md": ""} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	id := hex.EncodeToString(sum[:])
	dir := refstore.Store{Dir: s.Dir}.RefsDir(image.BareRef.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".tar.gz"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTag(image.BareRef, id); err != nil {
		t.Fatal(err)
	}
	return id
}
