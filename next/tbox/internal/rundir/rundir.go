// Package rundir unpacks an image into the per-run directory a harness
// session reads from, and opens an unpacked image again.
package rundir

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
)

const (
	manifestName = "manifest.json"
	promptName   = "PROMPT.md"
	maxManifest  = 8 << 20
)

// Run describes an unpacked image. Dir is the run directory, which holds the
// image directory and PROMPT.md.
type Run struct {
	Dir          string
	ImageDir     string
	SkillsDir    string
	PromptPath   string
	Name         string
	Tag          string
	Digest       string
	ImageVersion string
	Skills       []skill.Metadata
}

func newRun(dir string, man archive.Manifest) Run {
	image := filepath.Join(dir, "image")
	return Run{
		Dir:          dir,
		ImageDir:     image,
		SkillsDir:    filepath.Join(image, "skills"),
		PromptPath:   filepath.Join(dir, promptName),
		Name:         man.Name,
		Digest:       man.Digest,
		ImageVersion: man.ImageVersion,
		Skills:       man.Skills,
	}
}

// Prepare unpacks img for harness under home. The unpacking is staged in a
// temporary sibling and renamed, and an already complete run directory is
// reused untouched.
func Prepare(home paths.Home, img archive.Image, ref imgstore.Ref, harness string) (Run, error) {
	digest := img.Manifest.Digest
	if digest == "" || harness == "" {
		return Run{}, errors.New("image digest and harness are required")
	}
	dir := home.RunDir(digest, harness)
	run := newRun(dir, img.Manifest)
	run.Tag = ref.Tag
	if complete(run) {
		return run, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Run{}, err
	}
	unlock, err := LockDir(dir)
	if err != nil {
		return Run{}, err
	}
	defer unlock()
	// Another process may have finished the run while this one waited.
	if complete(run) {
		return run, nil
	}
	sweepStages(dir)
	stage, err := os.MkdirTemp(dir, ".stage-")
	if err != nil {
		return Run{}, err
	}
	defer os.RemoveAll(stage)
	if err := img.Unpack(filepath.Join(stage, "image")); err != nil {
		return Run{}, err
	}
	renderer, err := img.Renderer()
	if err != nil {
		return Run{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, promptName), []byte(renderer.Render(nil)), 0o600); err != nil {
		return Run{}, err
	}
	// Under the lock a run that is not complete is a leftover of a crash and
	// is replaced; a complete run is never removed. The image directory is
	// renamed last: its presence marks a complete run.
	for _, name := range []string{promptName, "image"} {
		target := filepath.Join(dir, name)
		if err := os.RemoveAll(target); err != nil {
			return Run{}, err
		}
		if err := os.Rename(filepath.Join(stage, name), target); err != nil {
			return Run{}, err
		}
	}
	return run, nil
}

// LockDir takes an exclusive lock on <dir>/.lock and returns its release.
// The directory must exist. Other packages use it to serialize their own
// writes into a directory shared by simultaneous launches.
func LockDir(dir string) (func(), error) {
	return flock.Lock(filepath.Join(dir, ".lock"))
}

// sweepStages removes staging directories left by crashed runs. The caller
// holds the lock, so none of them is in use.
func sweepStages(dir string) {
	stages, _ := filepath.Glob(filepath.Join(dir, ".stage-*"))
	for _, s := range stages {
		_ = os.RemoveAll(s)
	}
}

func complete(run Run) bool {
	for _, p := range []string{filepath.Join(run.ImageDir, manifestName), run.PromptPath} {
		if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// Open reads the manifest of an unpacked image directory.
func Open(imageDir string) (Run, error) {
	body, err := fsafe.ReadFileNoFollow(filepath.Join(imageDir, manifestName), maxManifest)
	if err != nil {
		return Run{}, fmt.Errorf("read image manifest: %w", err)
	}
	var man archive.Manifest
	if err := json.Unmarshal(body, &man); err != nil {
		return Run{}, fmt.Errorf("parse image manifest: %w", err)
	}
	if man.Name == "" {
		return Run{}, errors.New("image manifest has no name")
	}
	for _, s := range man.Skills {
		if s.Name == "" || !filepath.IsLocal(s.ArchiveRoot) {
			return Run{}, fmt.Errorf("image manifest has an invalid skill %q", s.Name)
		}
		if info, err := os.Lstat(filepath.Join(imageDir, s.ArchiveRoot)); err != nil || !info.IsDir() {
			return Run{}, fmt.Errorf("skill %s is missing from the image directory", s.Name)
		}
	}
	man.Digest = man.ID
	abs, err := filepath.Abs(imageDir)
	if err != nil {
		return Run{}, err
	}
	run := newRun(filepath.Dir(abs), man)
	run.ImageDir = abs
	run.SkillsDir = filepath.Join(abs, "skills")
	return run, nil
}
