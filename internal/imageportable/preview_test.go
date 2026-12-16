package imageportable

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/alekzonder/tariboy/internal/image"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestArtifactPackagingDependencies(t *testing.T) {
	t.Parallel()
	// portablearchive uses tidy, which has a database/sql cleanup helper.
	// The packaging service must not use SQL itself or link a database driver.
	out, err := exec.Command("go", "list", "-json=Imports,Deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	var pkg struct{ Imports, Deps []string }
	if err := json.Unmarshal(out, &pkg); err != nil || len(pkg.Deps) == 0 {
		t.Fatalf("missing production dependencies: %v", err)
	}
	for _, dep := range pkg.Imports {
		if dep == "database/sql" {
			t.Errorf("imageportable imports %s", dep)
		}
	}
	for _, dep := range pkg.Deps {
		if dep == "modernc.org/sqlite" || dep == "github.com/mattn/go-sqlite3" {
			t.Errorf("imageportable links %s", dep)
		}
		name, ok := strings.CutPrefix(dep, "github.com/alekzonder/tariboy/internal/")
		if !ok {
			continue
		}
		root, _, _ := strings.Cut(name, "/")
		switch root {
		case "image", "imageartifact", "imageprovenance", "paths", "modulecaps", "capabilities", "store":
			t.Errorf("imageportable depends on %s", dep)
		}
	}
}

func TestArtifactPreviewRejectsReplacementAfterRestart(t *testing.T) {
	t.Parallel()
	ref := image.Ref{Name: "demo", Tag: "v1"}
	original := buildInner(t, ref, "original")
	archive := exportInner(t, ref, original, manifestID(t, ref, original))
	base := t.TempDir()
	s := localService(base)
	preview, err := s.Preview(t.Context(), bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.StagingRoot, preview.ImportID, "image.tar.gz")
	if err := os.WriteFile(path, buildInner(t, ref, "replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	restarted := localService(base)
	if _, err := restarted.Apply(t.Context(), preview.ImportID, ""); err == nil {
		t.Fatal("applied a different valid archive under the original preview")
	}
	if (&image.Store{Dir: filepath.Join(base, "images")}).Exists(ref) {
		t.Fatal("replacement published")
	}
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := restarted.Apply(t.Context(), preview.ImportID, "")
	if err != nil || result.Digest != preview.Digest {
		t.Fatalf("retry = %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("consumed preview still present: %v", err)
	}
}

type countingInstaller struct {
	Artifacts
	calls            atomic.Int32
	started, release chan struct{}
	firstError       error
}

func (c *countingInstaller) InstallImageArtifact(ctx context.Context, d modproto.ImageArtifact, target string, body io.Reader) (modproto.ImageInstallResult, error) {
	if c.calls.Add(1) == 1 {
		if c.started != nil {
			close(c.started)
			<-c.release
		}
		if c.firstError != nil {
			return Result{}, c.firstError
		}
	}
	return c.Artifacts.InstallImageArtifact(ctx, d, target, body)
}

func stageExample(t *testing.T, s Service) Preview {
	t.Helper()
	ref := image.Ref{Name: "demo", Tag: "v1"}
	inner := buildInner(t, ref, "portable")
	archive := exportInner(t, ref, inner, manifestID(t, ref, inner))
	preview, err := s.Preview(t.Context(), bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	return preview
}

func TestArtifactPreviewConcurrentApplyToDifferentNames(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	first := localService(base)
	other := localService(base)
	provider := &countingInstaller{Artifacts: first.Artifacts, started: make(chan struct{}), release: make(chan struct{})}
	first.Artifacts, other.Artifacts = provider, provider
	p := stageExample(t, first)
	done := make(chan error, 1)
	go func() {
		_, err := first.Apply(t.Context(), p.ImportID, "first")
		done <- err
	}()
	select {
	case <-provider.started:
	case err := <-done:
		t.Fatalf("first apply returned before install: %v", err)
	}
	_, err := other.Apply(t.Context(), p.ImportID, "other")
	close(provider.release)
	if err == nil {
		t.Error("a second request applied the same preview")
	}
	if err := <-done; err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if provider.calls.Load() != 1 {
		t.Errorf("install calls = %d, want 1", provider.calls.Load())
	}
}

func TestArtifactPreviewFailedInstallRequiresExplicitRetry(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	s := localService(base)
	p := stageExample(t, s)
	unrelated := stageExample(t, s)
	failure := errors.New("install failed")
	provider := &countingInstaller{Artifacts: s.Artifacts, firstError: failure}
	s.Artifacts = provider
	if _, err := s.Apply(t.Context(), p.ImportID, ""); !errors.Is(err, failure) || provider.calls.Load() != 1 {
		t.Fatalf("first apply: %v, %d installs", err, provider.calls.Load())
	}
	restarted := localService(base)
	if got, err := restarted.Apply(t.Context(), p.ImportID, ""); err != nil || got.Digest != p.Digest {
		t.Fatalf("explicit retry = %+v, %v", got, err)
	}
	if got, err := restarted.Apply(t.Context(), unrelated.ImportID, ""); err != nil || !got.Reused {
		t.Fatalf("other preview = %+v, %v", got, err)
	}
	if _, err := s.Apply(t.Context(), unrelated.ImportID, "again"); err == nil || provider.calls.Load() != 1 {
		t.Fatal("reused preview was not consumed")
	}
}

func TestArtifactPreviewRejectsInvalidIDsAndCleansUp(t *testing.T) {
	t.Parallel()
	s := localService(t.TempDir())
	ref := image.Ref{Name: "demo", Tag: "v1"}
	archive := exportInner(t, ref, []byte("malformed"), "digest")
	if _, err := s.Preview(t.Context(), bytes.NewReader(archive), int64(len(archive))); err == nil {
		t.Fatal("preview accepted malformed archive")
	}
	assertEmptyWorkspace(t, s.StagingRoot)
	for _, id := range []string{"", ".", "..", "abcd", "../import", strings.Repeat("A", 32), strings.Repeat("z", 32)} {
		if _, err := s.Apply(t.Context(), id, ""); err == nil || err.Error() != "image portable: invalid apply request" {
			t.Errorf("apply %q: %v", id, err)
		}
	}
}

func assertEmptyWorkspace(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("workspace after failure: %v, %v", entries, err)
	}
}

type exportStream struct {
	Artifacts
	io.Reader
	closed   bool
	closeErr error
}

func (s *exportStream) Close() error {
	s.closed = true
	return s.closeErr
}

func (s *exportStream) OpenImageArtifact(context.Context, string) (modproto.ImageArtifact, io.ReadCloser, error) {
	return modproto.ImageArtifact{Ref: "demo:v1", Digest: "digest", Capabilities: []string{}, Size: 3, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))}, s, nil
}

func TestArtifactExportRejectsFailedStreamClose(t *testing.T) {
	t.Parallel()
	stream := &exportStream{Reader: strings.NewReader("abc"), closeErr: io.ErrUnexpectedEOF}
	s := Service{StagingRoot: t.TempDir(), Artifacts: stream}
	var out bytes.Buffer
	if err := s.Export(t.Context(), "demo:v1", &out); !errors.Is(err, stream.closeErr) || out.Len() != 0 {
		t.Fatalf("export error = %v, size = %d", err, out.Len())
	}
	assertEmptyWorkspace(t, s.StagingRoot)
}

func TestArtifactExportChecksStreamBeforeWriting(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]io.Reader{
		"short":    strings.NewReader("ab"),
		"long":     strings.NewReader("abcd"),
		"mismatch": strings.NewReader("xyz"),
		"failed":   iotest.ErrReader(io.ErrUnexpectedEOF),
	} {
		t.Run(name, func(t *testing.T) {
			stream := &exportStream{Reader: r}
			s := Service{StagingRoot: t.TempDir(), Artifacts: stream}
			var out bytes.Buffer
			if err := s.Export(t.Context(), "demo:v1", &out); err == nil || out.Len() != 0 || !stream.closed {
				t.Fatalf("export error = %v, size = %d, closed = %v", err, out.Len(), stream.closed)
			}
			assertEmptyWorkspace(t, s.StagingRoot)
		})
	}
}

func TestArtifactPreviewCleanupFailureStillConsumesID(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	s := localService(base)
	p := stageExample(t, s)
	stage, err := os.Open(filepath.Join(s.StagingRoot, p.ImportID))
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	// Retain a handle so we can restore permissions even after a rename.
	if err := stage.Chmod(0o500); err != nil {
		t.Fatal(err)
	}
	defer stage.Chmod(0o700)
	if os.Geteuid() == 0 {
		t.Skip("root can remove read-only directory contents")
	}
	if _, err := s.Apply(t.Context(), p.ImportID, "first"); err != nil {
		t.Fatal(err)
	}
	if names, err := stage.Readdirnames(-1); err != nil || len(names) == 0 {
		t.Fatalf("expected leftover files: %v, %v", names, err)
	}
	if _, err := localService(base).Apply(t.Context(), p.ImportID, "second"); err == nil {
		t.Fatal("cleanup failure let a second target install the same preview")
	}
}

func TestArtifactPreviewCannotClaimPreventsInstall(t *testing.T) {
	t.Parallel()
	s := localService(t.TempDir())
	p := stageExample(t, s)
	provider := &countingInstaller{Artifacts: s.Artifacts}
	s.Artifacts = provider
	if err := os.WriteFile(filepath.Join(s.StagingRoot, ".applying-"+p.ImportID), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(t.Context(), p.ImportID, ""); err == nil || provider.calls.Load() != 0 {
		t.Fatalf("unclaimed preview: %v, %d installs", err, provider.calls.Load())
	}
}

func TestArtifactPreviewReportsFailedRestoration(t *testing.T) {
	t.Parallel()
	s := localService(t.TempDir())
	p := stageExample(t, s)
	failure := errors.New("install failed")
	provider := &countingInstaller{Artifacts: s.Artifacts, started: make(chan struct{}), release: make(chan struct{}), firstError: failure}
	s.Artifacts = provider
	done := make(chan error, 1)
	go func() {
		_, err := s.Apply(t.Context(), p.ImportID, "")
		done <- err
	}()
	select {
	case <-provider.started:
	case err := <-done:
		t.Fatalf("apply returned before install: %v", err)
	}
	// Block the reverse rename while the provider holds the claim.
	err := os.WriteFile(filepath.Join(s.StagingRoot, p.ImportID), nil, 0o600)
	close(provider.release)
	applyErr := <-done
	if err != nil {
		t.Fatal(err)
	}
	var restoreErr *os.LinkError
	if !errors.Is(applyErr, failure) || !errors.As(applyErr, &restoreErr) {
		t.Fatalf("expected install and restore errors, got %v", applyErr)
	}
}
