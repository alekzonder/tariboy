package regclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/storesvc"
)

func sha256hex(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestPushThenPullMovesBytesAndVerifies(t *testing.T) {
	storeDir := t.TempDir()
	srv, err := storesvc.New(storesvc.Config{AllowInsecure: true, DataDir: storeDir, DBPath: filepath.Join(storeDir, "s.db")})
	if err != nil {
		t.Fatal(err)
	}
	srv.SeedToken("rw", storesvc.ScopeReadWrite)
	ts := httptest.NewServer(srv.Handler())
	defer func() { ts.Close(); srv.Close() }()

	cl, err := NewClient(ts.URL, "rw", "")
	if err != nil {
		t.Fatal(err)
	}
	srcImages := t.TempDir()
	ref, digest := buildImage(t, srcImages)
	pres, err := Push(context.Background(), srcImages, ref, cl)
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if pres.Digest != digest || !pres.Pushed {
		t.Fatalf("Push result = %+v", pres)
	}
	// Second push is a no-op (HEAD-skip).
	pres2, _ := Push(context.Background(), srcImages, ref, cl)
	if !pres2.Skipped {
		t.Fatalf("second Push should skip, got %+v", pres2)
	}

	// Pull into a FRESH image dir; the installed sidecar digest must match.
	dstImages := t.TempDir()
	if _, err := Pull(context.Background(), dstImages, ref, cl); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	pulled, err := (&image.Store{Dir: dstImages}).ArchiveBytes(ref)
	if err != nil {
		t.Fatalf("pulled archive: %v", err)
	}
	if sha256hex(pulled) != digest {
		t.Fatalf("pulled digest = %s, want %s", sha256hex(pulled), digest)
	}
}

// TestPullRejectsDigestMismatch is the load-bearing security invariant: a
// tampered/corrupt download (bytes whose sha256 disagrees with the server's
// advertised digest) MUST be rejected before install — no .tar.gz, no sidecar,
// no temp left behind, and nothing retrievable from the local store.
func TestPullRejectsDigestMismatch(t *testing.T) {
	tampered := []byte("tampered-bytes")
	// Server lies: advertises a digest that does NOT match the body it serves.
	bogus := sha256hex([]byte("what-you-expected"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Tariboy-Digest", bogus)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(tampered)
	}))
	defer srv.Close()

	cl, err := NewClient(srv.URL, "rw", "")
	if err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "demo", Tag: "latest"}

	dst := t.TempDir()
	_, err = Pull(context.Background(), dst, ref, cl)
	if err == nil {
		t.Fatal("Pull must reject a digest mismatch, got nil error")
	}
	if !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected a digest-mismatch error, got %v", err)
	}

	// Nothing must be installed, and no staging file may be left behind.
	if (&image.Store{Dir: dst}).Exists(image.Ref{Name: "demo", Tag: "latest"}) {
		t.Fatalf("rejected pull must NOT install the archive (stat err=%v)", err)
	}
	requireNoTempFiles(t, dst)

	// And it must not be retrievable from the local store.
	if (&image.Store{Dir: dst}).Exists(ref) {
		t.Fatal("rejected pull must not be locally retrievable")
	}
}

// requireNoTempFiles fails when a rejected pull left staging files behind.
func requireNoTempFiles(t *testing.T, root string) {
	t.Helper()
	if err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasSuffix(info.Name(), ".tmp") {
			t.Fatalf("rejected pull left a leftover file: %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPullRejectsInvalidArchiveWithoutReplacingExisting(t *testing.T) {
	bad := []byte("not an image archive")
	digest := sha256hex(bad)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Tariboy-Digest", digest)
		_, _ = w.Write(bad)
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, "rw", "")
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	ref, _ := buildImage(t, dst)
	store := &image.Store{Dir: dst}
	want, err := store.ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Pull(context.Background(), dst, ref, client); err == nil {
		t.Fatal("correct-digest invalid archive was installed")
	}
	got, err := store.ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("invalid pull replaced the existing image")
	}
}

// TestPullRejectsMissingDigest is the fail-closed counterpart to
// TestPullRejectsDigestMismatch: when the store OMITS the
// X-Tariboy-Digest response header entirely, Pull must NOT fall back to
// "skip verification" — it must refuse to install unverified bytes, exactly
// as if the digest had mismatched.
func TestPullRejectsMissingDigest(t *testing.T) {
	body := []byte("valid-looking-archive-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Deliberately do NOT set X-Tariboy-Digest.
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	cl, err := NewClient(srv.URL, "rw", "")
	if err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "demo", Tag: "latest"}

	dst := t.TempDir()
	_, err = Pull(context.Background(), dst, ref, cl)
	if err == nil {
		t.Fatal("Pull must reject a missing digest header, got nil error")
	}
	if !strings.Contains(err.Error(), "no digest") {
		t.Fatalf("expected a missing-digest error, got %v", err)
	}

	// Nothing must be installed, and no staging file may be left behind.
	if (&image.Store{Dir: dst}).Exists(image.Ref{Name: "demo", Tag: "latest"}) {
		t.Fatalf("rejected pull must NOT install the archive (stat err=%v)", err)
	}
	requireNoTempFiles(t, dst)

	// And it must not be retrievable from the local store.
	if (&image.Store{Dir: dst}).Exists(ref) {
		t.Fatal("rejected pull must not be locally retrievable")
	}
}

// buildVersioned builds demo:latest declaring image_version 1.0.0 with prompt
// body into imagesDir and returns its archive bytes.
func buildVersioned(t *testing.T, imagesDir, body string) (image.Ref, []byte) {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"),
		[]byte("schema_version: 2\nimage_version: 1.0.0\ncapabilities: []\nskills: []\nprompts:\n  - file: ./task.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "task.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := imagefile.ParseV2(src)
	if err != nil {
		t.Fatal(err)
	}
	ref := image.Ref{Name: "demo", Tag: "latest"}
	store := &image.Store{Dir: imagesDir}
	if _, err := image.BuildV2(parsed, imagefile.ResolveRoots{}, ref, store, time.Now, nil); err != nil {
		t.Fatal(err)
	}
	archive, err := store.ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	return ref, archive
}

func TestPullRefusesConflictingImageVersion(t *testing.T) {
	dst := t.TempDir()
	ref, want := buildVersioned(t, dst, "local\n")
	_, remote := buildVersioned(t, t.TempDir(), "remote\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Tariboy-Digest", sha256hex(remote))
		_, _ = w.Write(remote)
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, "rw", "")
	if err != nil {
		t.Fatal(err)
	}
	var conflict *image.VersionConflictError
	if _, err := Pull(context.Background(), dst, ref, client); !errors.As(err, &conflict) {
		t.Fatalf("Pull err = %v, want VersionConflictError", err)
	}
	got, err := (&image.Store{Dir: dst}).ArchiveBytes(ref)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("conflicting pull moved the tag")
	}
}
