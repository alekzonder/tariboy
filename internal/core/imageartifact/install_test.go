package imageartifact

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulecaps"
	"github.com/alekzonder/tariboy/internal/image"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func installFixture(t *testing.T, version string, capabilities ...string) (modproto.ImageArtifact, []byte) {
	t.Helper()
	src := Service{Images: &image.Store{Dir: t.TempDir()}}
	ref := image.Ref{Name: "source", Tag: "release"}
	buildExportImage(t, src.Images, ref, version, capabilities...)
	artifact, stream, err := src.OpenImageArtifact(t.Context(), ref.String())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	body, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	return artifact, body
}

func TestValidateImageArtifactAndInstallCheckMetadata(t *testing.T) {
	t.Parallel()
	a, body := installFixture(t, "", "second", "first")
	// A different gzip timestamp gives another valid stream with the same
	// size, manifest and content digest. Only the transport hash changes.
	swapped := slices.Clone(body)
	swapped[4] ^= 1
	ref, _ := image.ParseRef(a.Ref)
	if m, err := image.ValidatePortableArchive(swapped, ref); err != nil || m.Digest != a.Digest {
		t.Fatalf("invalid replacement fixture: %v, digest %q", err, m.Digest)
	}
	for _, tc := range []struct {
		name   string
		change func(*modproto.ImageArtifact)
		body   []byte
		want   string
	}{
		{"swapped", nil, swapped, "sha256 mismatch"},
		{"truncated", nil, body[:len(body)-1], "size mismatch"},
		{"trailing", nil, append(slices.Clone(body), 0), "size mismatch"},
		{"excessive", func(a *modproto.ImageArtifact) { a.Size = image.MaxPortableImageCompressed + 1 }, body, "size"},
		{"negative", func(a *modproto.ImageArtifact) { a.Size = -1 }, body, "size"},
		{"reserved", func(a *modproto.ImageArtifact) { a.Ref = "bare" }, body, "invalid image ref"},
		{"other name", func(a *modproto.ImageArtifact) { a.Ref = "other" }, body, "runnable artifact"},
		{"digest", func(a *modproto.ImageArtifact) { a.Digest = a.SHA256 }, body, "image digest mismatch"},
		{"order", func(a *modproto.ImageArtifact) { a.Capabilities = []string{"first", "second"} }, body, "capability metadata mismatch"},
		{"missing", func(a *modproto.ImageArtifact) { a.Capabilities = nil }, body, "capability metadata mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			artifact := a
			if tc.change != nil {
				tc.change(&artifact)
			}
			s := Service{Images: &image.Store{Dir: t.TempDir()}, ExternalCapabilities: func(string) (modulecaps.ResolvedCapability, error) {
				return modulecaps.ResolvedCapability{Installed: true}, nil
			}}
			err := s.ValidateImageArtifact(t.Context(), artifact, bytes.NewReader(tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate error = %v, want %q", err, tc.want)
			}
			_, err = s.InstallImageArtifact(t.Context(), artifact, "copy", bytes.NewReader(tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("install error = %v, want %q", err, tc.want)
			}
			if s.Images.Exists(image.Ref{Name: "copy", Tag: "latest"}) {
				t.Fatal("published rejected bytes")
			}
		})
	}
}

func TestInstallImageArtifactRechecksCapabilitiesBeforeReuse(t *testing.T) {
	t.Parallel()
	a, body := installFixture(t, "", "external")
	missing := errors.New("capability offline")
	installed := false
	s := Service{Images: &image.Store{Dir: t.TempDir()}, ExternalCapabilities: func(name string) (modulecaps.ResolvedCapability, error) {
		if !installed || name != "external" {
			return modulecaps.ResolvedCapability{}, missing
		}
		return modulecaps.ResolvedCapability{Installed: true}, nil
	}}
	if err := s.ValidateImageArtifact(t.Context(), a, bytes.NewReader(body)); !errors.Is(err, missing) || !strings.Contains(err.Error(), "invalid runnable artifact") {
		t.Fatalf("missing capability at preview: %v", err)
	}
	installed = true
	if err := s.ValidateImageArtifact(t.Context(), a, bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstallImageArtifact(t.Context(), a, "", bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	installed = false
	if _, err := s.InstallImageArtifact(t.Context(), a, "", bytes.NewReader(body)); !errors.Is(err, missing) || !strings.Contains(err.Error(), "incompatible runnable artifact") {
		t.Fatalf("missing capability on reuse: %v", err)
	}
}

func TestInstallImageArtifactReadsBeforeLockAndHonorsCancellation(t *testing.T) {
	t.Parallel()
	a, body := installFixture(t, "", "external")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := Service{Images: &image.Store{Dir: t.TempDir()}, ExternalCapabilities: func(string) (modulecaps.ResolvedCapability, error) {
		cancel()
		return modulecaps.ResolvedCapability{Installed: true}, nil
	}}
	target := image.Ref{Name: "waiting", Tag: "latest"}
	unlock := image.LockRef(target.Name)
	done := make(chan error, 1)
	go func() {
		_, err := s.InstallImageArtifact(ctx, a, target.String(), iotest.ErrReader(io.ErrUnexpectedEOF))
		done <- err
	}()
	select {
	case err := <-done:
		unlock()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("read error = %v", err)
		}
	case <-time.After(5 * time.Second):
		unlock()
		t.Fatal("reader waited for the target lock")
	}
	if _, err := s.InstallImageArtifact(ctx, a, target.String(), bytes.NewReader(body)); !errors.Is(err, context.Canceled) || s.Images.Exists(target) {
		t.Fatalf("canceled during validation: %v", err)
	}
	if err := s.ValidateImageArtifact(ctx, a, iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, context.Canceled) {
		t.Fatalf("already canceled: %v", err)
	}
}

func TestInstallImageArtifactOverridesAndReuse(t *testing.T) {
	t.Parallel()
	a, body := installFixture(t, "1.2.3")
	s := Service{Images: &image.Store{Dir: t.TempDir()}}
	for _, bad := range []string{"bare", "../x"} {
		if _, err := s.InstallImageArtifact(t.Context(), a, bad, bytes.NewReader(body)); err == nil || !strings.Contains(err.Error(), "invalid target ref") {
			t.Fatalf("invalid override %q: %v", bad, err)
		}
	}
	for _, tc := range []struct {
		override string
		target   image.Ref
		renamed  bool
	}{
		{"copy", image.Ref{Name: "copy", Tag: "latest"}, true},
		{"", image.Ref{Name: "source", Tag: "release"}, false},
		{"source:next", image.Ref{Name: "source", Tag: "next"}, false},
	} {
		for _, reused := range []bool{false, true} {
			got, err := s.InstallImageArtifact(t.Context(), a, tc.override, bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			stored, err := s.Images.Inspect(tc.target)
			if err != nil || got.Ref != tc.target.String() || got.Digest != stored.Digest || got.Reused != reused {
				t.Fatalf("override %q, want reuse %v: got %+v, stored digest %s (%v)", tc.override, reused, got, stored.Digest, err)
			}
			if (got.Digest != a.Digest) != tc.renamed {
				t.Fatalf("unexpected digest for %s: %s vs %s", got.Ref, got.Digest, a.Digest)
			}
		}
	}
}

func TestInstallImageArtifactVersionConflict(t *testing.T) {
	t.Parallel()
	a, body := installFixture(t, "1.2.3")
	s := Service{Images: &image.Store{Dir: t.TempDir()}}
	target, _ := image.ParseRef(a.Ref)
	previous := buildExportImage(t, s.Images, target, "1.2.3", "different")
	_, err := s.InstallImageArtifact(t.Context(), a, "", bytes.NewReader(body))
	var conflict *image.VersionConflictError
	if !errors.As(err, &conflict) || conflict.Current != previous.Digest || conflict.New != a.Digest {
		t.Fatalf("version conflict = %v", err)
	}
	if id, err := s.Images.Resolve(target); err != nil || id != previous.Digest {
		t.Fatalf("tag after conflict = %s, %v", id, err)
	}
}

// withVersionID replaces the fixed-width manifest ID without changing the
// tar member size or any of the content hashed by the store.
func withVersionID(t *testing.T, body []byte, digest, id string) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var equivalent bytes.Buffer
	w := gzip.NewWriter(&equivalent)
	if _, err := w.Write(bytes.Replace(raw, []byte(digest), []byte(id), 1)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return equivalent.Bytes()
}

func TestInstallImageArtifactEquivalentVersion(t *testing.T) {
	t.Parallel()
	a, body := installFixture(t, "1.2.3")
	target, _ := image.ParseRef(a.Ref)
	id := image.RefID(target.Name, "1.2.3")
	s := Service{Images: &image.Store{Dir: t.TempDir()}}
	if _, err := s.Images.InstallArchive(target, withVersionID(t, body, a.Digest, id)); err != nil {
		t.Fatal(err)
	}
	got, err := s.InstallImageArtifact(t.Context(), a, "", bytes.NewReader(body))
	if err != nil || got != (modproto.ImageInstallResult{Ref: a.Ref, Digest: id, Reused: true}) {
		t.Fatalf("equivalent version: %+v, %v", got, err)
	}
	got, err = s.InstallImageArtifact(t.Context(), a, "source:next", bytes.NewReader(body))
	if err != nil || got != (modproto.ImageInstallResult{Ref: "source:next", Digest: id}) {
		t.Fatalf("new tag for equivalent version: %+v, %v", got, err)
	}

	// The same version-derived ID can also name different content.
	other, data := installFixture(t, "1.2.3", "assessments")
	data = withVersionID(t, data, other.Digest, id)
	other.Digest, other.Size, other.SHA256 = id, int64(len(data)), artifactSHA256(data)
	_, err = s.InstallImageArtifact(t.Context(), other, "", bytes.NewReader(data))
	var conflict *image.VersionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("different content with the same version ID: %v", err)
	}
}
