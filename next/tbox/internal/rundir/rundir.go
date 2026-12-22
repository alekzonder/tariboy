// Package rundir prepares standalone sessions from verified image snapshots.
package rundir

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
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

// Run keeps the harness files separate from the shared snapshot.
type Run struct {
	Dir, ImageDir, SkillsDir, PromptPath string
	Name, Tag, Digest                    string
	Skills                               []skill.Metadata
}

func ImageRoot(home paths.Home, name string) string {
	return filepath.Join(home.RunRoot(), url.PathEscape(name))
}

// Prepare renders only static instructions. Native harness adapters read skills from the snapshot.
func Prepare(home paths.Home, img archive.Image, snapshot, harness string) (Run, error) {
	m := img.Manifest
	if len(m.MCP) > 0 {
		return Run{}, errors.New("tbox run does not support images with MCP servers")
	}
	if m.Digest == "" || harness == "" || snapshot == "" {
		return Run{}, errors.New("image digest, snapshot and harness are required")
	}
	if m.Name == "" {
		m.Name = "sha256:" + m.Digest
	}
	dir := filepath.Join(ImageRoot(home, m.Name), m.Digest, harness)
	run := Run{
		Dir: dir, PromptPath: filepath.Join(dir, promptName),
		ImageDir: snapshot, SkillsDir: filepath.Join(snapshot, "skills"),
		Name: m.Name, Tag: m.Tag, Digest: m.Digest, Skills: m.Skills,
	}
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
	if complete(run) {
		return run, nil
	}
	renderer, err := img.Renderer()
	if err != nil {
		return Run{}, err
	}
	if err := imgstore.WriteFileAtomic(run.PromptPath, []byte(renderer.Render(nil))); err != nil {
		return Run{}, err
	}
	return run, nil
}

// LockDir takes an exclusive lock on <dir>/.lock and returns its release.
// The directory must exist. Other packages use it to serialize their own
// writes into a directory shared by simultaneous launches.
func LockDir(dir string) (func(), error) {
	return flock.Lock(filepath.Join(dir, ".lock"))
}

func complete(run Run) bool {
	info, err := os.Lstat(run.PromptPath)
	return err == nil && info.Mode().IsRegular()
}

// Open reads skill metadata for agent mode from a snapshot.
func Open(imageDir string) (Run, error) {
	body, err := fsafe.ReadFileNoFollow(filepath.Join(imageDir, manifestName), maxManifest)
	if err != nil {
		return Run{}, fmt.Errorf("read image manifest: %w", err)
	}
	var man archive.Manifest
	if err := json.Unmarshal(body, &man); err != nil {
		return Run{}, fmt.Errorf("parse image manifest: %w", err)
	}
	if man.SchemaVersion == 0 {
		return Run{}, errors.New("image manifest has no schema version")
	}
	for _, s := range man.Skills {
		if s.Name == "" || !filepath.IsLocal(s.ArchiveRoot) {
			return Run{}, fmt.Errorf("image manifest has an invalid skill %q", s.Name)
		}
		if info, err := os.Lstat(filepath.Join(imageDir, s.ArchiveRoot)); err != nil || !info.IsDir() {
			return Run{}, fmt.Errorf("skill %s is missing from the image directory", s.Name)
		}
	}
	abs, err := filepath.Abs(imageDir)
	if err != nil {
		return Run{}, err
	}
	return Run{ImageDir: abs, SkillsDir: filepath.Join(abs, "skills"), Skills: man.Skills}, nil
}
