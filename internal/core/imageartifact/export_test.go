package imageartifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulecaps"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
)

func buildExportImage(t *testing.T, store *image.Store, ref image.Ref, version string, capabilities ...string) image.Manifest {
	t.Helper()
	src := &imagefile.V2{SchemaVersion: 2, ImageVersion: version}
	for _, name := range capabilities {
		src.Capabilities = append(src.Capabilities, imagefile.V2Capability{Name: name})
	}
	manifest, err := image.BuildV2(src, imagefile.ResolveRoots{}, ref, store, time.Now, func(string) (modulecaps.ResolvedCapability, error) {
		return modulecaps.ResolvedCapability{Installed: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestOpenImageArtifact(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		input        string
		version      string
		capabilities []string
	}{
		{"demo", "", []string{}},
		{"demo:1.2.3", "1.2.3", []string{"widget-z", "widget-a"}},
	} {
		t.Run(tt.input, func(t *testing.T) {
			store := &image.Store{Dir: t.TempDir()}
			ref, err := image.ParseRef(tt.input)
			if err != nil {
				t.Fatal(err)
			}
			manifest := buildExportImage(t, store, ref, tt.version, tt.capabilities...)
			want, err := store.ArchiveBytes(ref)
			if err != nil {
				t.Fatal(err)
			}
			// Export requires no installed capabilities on the sender.
			svc := Service{Images: store}
			meta, stream, err := svc.OpenImageArtifact(t.Context(), tt.input)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(stream)
			if closeErr := stream.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("export differs from published bytes, read error = %v", err)
			}
			if meta.Ref != ref.String() || meta.Digest != manifest.Digest || meta.Capabilities == nil || !slices.Equal(meta.Capabilities, tt.capabilities) {
				t.Fatalf("metadata = %+v, want %s digest %s and capabilities %v", meta, ref, manifest.Digest, tt.capabilities)
			}
			if meta.Size != int64(len(want)) || meta.SHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) {
				t.Fatalf("incorrect transport metadata = %+v", meta)
			}
		})
	}
}

func TestOpenImageArtifactReleasesLockBeforeRead(t *testing.T) {
	t.Parallel()
	store := &image.Store{Dir: t.TempDir()}
	ref := image.Ref{Name: "moving", Tag: "latest"}
	other := buildExportImage(t, store, image.Ref{Name: ref.Name, Tag: "next"}, "", "new-capability")
	original := buildExportImage(t, store, ref, "", "old-capability")
	meta, stream, err := (Service{Images: store}).OpenImageArtifact(t.Context(), ref.String())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	// A publisher must be able to move the tag while the consumer is idle.
	done := make(chan error, 1)
	go func() {
		done <- image.WithRefLock(ref.Name, func() error { return store.SetTag(ref, other.Digest) })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("unread stream blocked tag replacement")
	}

	body, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := image.ValidatePortableArchive(body, ref)
	if err != nil {
		t.Fatal(err)
	}
	if actual.Digest != original.Digest || meta.Digest != actual.Digest || !slices.Equal(meta.Capabilities, []string{"old-capability"}) {
		t.Fatalf("got %+v and stream digest %s, want %s", meta, actual.Digest, original.Digest)
	}
}

func TestOpenImageArtifactErrors(t *testing.T) {
	t.Parallel()
	svc := Service{Images: &image.Store{Dir: t.TempDir()}}
	for _, ref := range []string{"../bad", "missing"} {
		if _, stream, err := svc.OpenImageArtifact(t.Context(), ref); err == nil || stream != nil {
			t.Fatalf("open %q returned stream %v, error %v", ref, stream, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, stream, err := svc.OpenImageArtifact(ctx, "demo"); !errors.Is(err, context.Canceled) || stream != nil {
		t.Fatalf("canceled open returned stream %v, error %v", stream, err)
	}
	ref := image.Ref{Name: "oversized", Tag: "latest"}
	buildExportImage(t, svc.Images, ref, "")
	path, err := svc.Images.ArchivePath(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, image.MaxPortableImageCompressed+1); err != nil {
		t.Fatal(err)
	}
	if _, stream, err := svc.OpenImageArtifact(t.Context(), ref.String()); err == nil || !strings.Contains(err.Error(), "compressed size limit") || stream != nil {
		t.Fatalf("oversized open returned stream %v, error %v", stream, err)
	}
}

func TestOpenImageArtifactDuringTagReplacement(t *testing.T) {
	t.Parallel()
	store := &image.Store{Dir: t.TempDir()}
	ref := image.Ref{Name: "concurrent", Tag: "latest"}
	first := buildExportImage(t, store, ref, "", "widget-one")
	second := buildExportImage(t, store, image.Ref{Name: ref.Name, Tag: "next"}, "", "widget-two")
	ids := []string{second.Digest, first.Digest}
	const rounds = 24
	done := make(chan error, 1)
	go func() {
		for i := range rounds {
			if err := image.WithRefLock(ref.Name, func() error { return store.SetTag(ref, ids[i%2]) }); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	t.Cleanup(func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	svc := Service{Images: store}
	for range rounds {
		meta, stream, err := svc.OpenImageArtifact(t.Context(), ref.String())
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(stream)
		stream.Close()
		if err != nil {
			t.Fatal(err)
		}
		manifest, err := image.ValidatePortableArchive(body, ref)
		if err != nil {
			t.Fatal(err)
		}
		if meta.Digest != manifest.Digest || !slices.Equal(meta.Capabilities, []string{manifest.Capabilities[0].Name}) {
			t.Fatalf("metadata %+v does not describe archive %s", meta, manifest.Digest)
		}
	}
}
