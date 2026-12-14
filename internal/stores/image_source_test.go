package stores

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/imagefile"
)

func imageSourceCatalog(t *testing.T, root string) *Catalog {
	t.Helper()
	c, db := openCatalog(t, t.TempDir())
	t.Cleanup(func() { db.Close() })
	if _, err := c.Add(t.Context(), "team", root, ""); err != nil {
		t.Fatal(err)
	}
	return c
}

func commitImageSource(t *testing.T, root string) string {
	t.Helper()
	gitRun(t, "init", "-q", root)
	gitRun(t, "-C", root, "add", ".")
	gitRun(t, "-C", root, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "test")
	commit, err := output(t.Context(), root, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return commit
}

func openImageSource(t *testing.T, c *Catalog, automatic bool) *ImageSource {
	t.Helper()
	s, err := c.OpenImageSource(t.Context(), "team/demo", automatic)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func assertImageSourceReleased(t *testing.T, c *Catalog) {
	t.Helper()
	files, err := os.ReadDir(filepath.Join(c.BaseDir, "image-build"))
	if len(files) != 0 || err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("image-build after release = %v, %v", files, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, release, err := c.PrepareBuild(ctx, "team/demo")
	if err != nil {
		t.Fatalf("reopen working copy: %v", err)
	}
	release()
}

func imageSourceFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func imageSourceInstaller(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\nset -eu\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Sequential because the catalog lock is shared and the fake installer sets PATH.
func TestImageSourceAutomatic(t *testing.T) {
	const (
		rootLock  = `{"skills":{}}` + "\n"
		baseLock  = `{"skills":{},"layer":1}` + "\n"
		childLock = `{"skills":{},"layer":2}` + "\n"
	)
	root := t.TempDir()
	writeImage(t, root, "base", "")
	writeImage(t, root, "demo", "")
	dir := filepath.Join(root, "images", "demo")
	imageSourceFile(t, dir, imagefile.DefaultFilename, "schema_version: 2\nextends: [../base]\nplugins: []\nprompts: []\n")
	imageSourceFile(t, root, skillsLockFile, rootLock)
	imageSourceFile(t, filepath.Join(root, "images", "base"), skillsLockFile, baseLock)
	imageSourceFile(t, dir, skillsLockFile, childLock)
	commit := commitImageSource(t, root)
	check, err := NewLockCheck(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	writeImage(t, root, "demo", "9.9.9")
	c := imageSourceCatalog(t, root)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("TRACE", trace)
	imageSourceInstaller(t, "cat skills-lock.json >> \"$TRACE\"\necho changed > skills-lock.json\nprintf 'installer output'")
	s := openImageSource(t, c, true)
	if s.SourcePath != dir || s.Path == dir || s.Name != "demo" || s.Commit != commit || s.LockDigest != check.Digest() {
		t.Fatalf("opened source = %+v", s)
	}
	s.Close()
	s.Close()
	if _, err := s.Prepare(t.Context(), "", nil); err == nil {
		t.Fatal("prepared a closed source")
	}
	assertImageSourceReleased(t, c)
	if _, err := os.Stat(trace); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("installer ran on open: %v", err)
	}

	s = openImageSource(t, c, true)
	var out bytes.Buffer
	build, err := s.Prepare(t.Context(), "", &out)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(trace)
	if err != nil || string(got) != rootLock+baseLock+childLock || strings.Count(out.String(), "installer output") != 3 {
		t.Fatalf("installer trace %q, %v, output %q", got, err, &out)
	}
	if _, err := s.Prepare(t.Context(), "", nil); err == nil {
		t.Fatal("prepared twice")
	}
	if build == s.Path || s.Path == dir {
		t.Fatalf("assembly %q, export %q, checkout %q", build, s.Path, dir)
	}
	for _, path := range []string{s.Path, build} {
		if _, err := imagefile.ParseV2(path); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.OpenImageSource(ctx, "team/demo", false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second open while prepared: %v", err)
	}
	s.Close()
	assertImageSourceReleased(t, c)
}

// Sequential because the fake installer sets PATH.
func TestImageSourcePlain(t *testing.T) {
	root := t.TempDir()
	writeImage(t, root, "demo", "")
	dir := filepath.Join(root, "images", "demo")
	imageSourceFile(t, root, skillsLockFile, "root\n")
	imageSourceFile(t, dir, skillsLockFile, "image\n")
	imageSourceInstaller(t, "cat skills-lock.json\necho changed > skills-lock.json\nprintf 'partial'")
	c := imageSourceCatalog(t, root)
	s := openImageSource(t, c, false)
	if s.SourcePath != dir || s.Path != dir || s.Commit != "" || s.LockDigest != "" {
		t.Fatalf("manual source = %+v", s)
	}
	var out bytes.Buffer
	build, err := s.Prepare(t.Context(), "", &out)
	if err != nil || build != dir || !strings.Contains(out.String(), "root\npartial\n") || !strings.HasSuffix(out.String(), "image\npartial\n") {
		t.Fatalf("prepare = %q, %v, output %q", build, err, &out)
	}
	s.Close()
	for path, want := range map[string]string{root: "root\n", dir: "image\n"} {
		if got, err := os.ReadFile(filepath.Join(path, skillsLockFile)); err != nil || string(got) != want {
			t.Fatalf("lock in %s = %q, %v", path, got, err)
		}
	}
}

type cancelInstallWriter struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelInstallWriter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if strings.Contains(w.String(), "rewritten") {
		w.cancel()
	}
	return n, err
}

// Sequential because the fake installer sets PATH.
func TestImageSourceInterrupted(t *testing.T) {
	root := t.TempDir()
	writeImage(t, root, "demo", "")
	imageSourceFile(t, root, skillsLockFile, "original")
	imageSourceInstaller(t, "echo changed > skills-lock.json\nprintf rewritten\nexec sleep 10")
	c := imageSourceCatalog(t, root)
	s := openImageSource(t, c, false)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	out := &cancelInstallWriter{cancel: cancel}
	if _, err := s.Prepare(ctx, "", out); !errors.Is(err, context.Canceled) {
		t.Fatalf("prepare = %v, output %q", err, out)
	}
	s.Close()
	if got, err := os.ReadFile(filepath.Join(root, skillsLockFile)); err != nil || string(got) != "original" {
		t.Fatalf("restored lock = %q, %v", got, err)
	}
	assertImageSourceReleased(t, c)
}

// Sequential because the catalog lock is shared.
func TestImageSourceOpenFailure(t *testing.T) {
	root := t.TempDir()
	writeImage(t, root, "demo", "")
	// A directory in place of a lock fails after the export is acquired.
	lockDir := filepath.Join(root, skillsLockFile)
	if err := os.Mkdir(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	imageSourceFile(t, lockDir, "file", "")
	commitImageSource(t, root)
	c := imageSourceCatalog(t, root)
	if s, err := c.OpenImageSource(t.Context(), "team/demo", true); s != nil || err == nil {
		t.Fatalf("opened invalid lock: %+v, %v", s, err)
	} else if _, ok := errors.AsType[*ImagefileError](err); !ok || errors.Unwrap(err) == nil {
		t.Fatalf("lost lock error: %v", err)
	}
	assertImageSourceReleased(t, c)
}

// Sequential because the fake installer sets PATH.
func TestImageSourceInheritedLockMismatch(t *testing.T) {
	root := t.TempDir()
	writeImage(t, root, "demo", "")
	writeImage(t, root, "base", "")
	imageSourceFile(t, filepath.Join(root, "images", "demo"), imagefile.DefaultFilename, "schema_version: 2\nextends: [../base]\nplugins: []\nprompts: []\n")
	imageSourceFile(t, filepath.Join(root, "images", "base"), skillsLockFile, `{"skills":{"missing":{"computedHash":"abc"}}}`)
	commitImageSource(t, root)
	c := imageSourceCatalog(t, root)
	imageSourceInstaller(t, "echo changed > skills-lock.json")
	s := openImageSource(t, c, true)
	if _, err := s.Prepare(t.Context(), "", nil); !errors.Is(err, ErrLockMismatch) || !strings.Contains(err.Error(), "images/base/skills-lock.json: skill missing: is not installed") {
		t.Fatalf("inherited lock failure = %v", err)
	}
	s.Close()
	assertImageSourceReleased(t, c)
}

// Sequential because the catalog lock is shared.
func TestImageSourceAssembly(t *testing.T) {
	root := t.TempDir()
	writeImage(t, root, "demo", "")
	dir := filepath.Join(root, "images", "demo")
	c := imageSourceCatalog(t, root)
	for _, body := range []string{"schema_version: invalid", "schema_version: 2\nextends: [../missing]\nplugins: []\nprompts: []\n"} {
		imageSourceFile(t, dir, imagefile.DefaultFilename, body)
		s := openImageSource(t, c, false)
		_, err := s.Prepare(t.Context(), "", nil)
		if _, ok := errors.AsType[*ImagefileError](err); !ok || errors.Unwrap(err) == nil {
			t.Fatalf("lost imagefile error: %v", err)
		}
		s.Close()
		assertImageSourceReleased(t, c)
	}

	plugins := t.TempDir()
	imageSourceFile(t, plugins, "guide.md", "instructions")
	writeImage(t, root, "base", "")
	imageSourceFile(t, filepath.Join(root, "images", "base"), imagefile.DefaultFilename, "schema_version: 2\nplugins: []\nprompts: [{file: $PLUGINS/guide.md}]\n")
	imageSourceFile(t, dir, "local.md", "instructions")
	imageSourceFile(t, dir, imagefile.DefaultFilename, "schema_version: 2\nextends: [../base]\nplugins: []\nprompts: [{file: ./local.md}]\n")
	s := openImageSource(t, c, false)
	build, err := s.Prepare(t.Context(), plugins, nil)
	if err != nil {
		t.Fatal(err)
	}
	src, err := imagefile.ParseV2(build)
	if err != nil || len(src.Prompts) != 1 || src.Prompts[0].File != "$PLUGINS/guide.md" {
		t.Fatalf("merged prompts: %+v, %v", src, err)
	}
	s.Close()
	assertImageSourceReleased(t, c)
}
