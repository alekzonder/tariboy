// Package image connects the shared image store to private agent snapshots.
package image

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
)

type Store struct{ Dir string }

type Info struct {
	Name         string   `json:"name"`
	Digest       string   `json:"digest"`
	ImageVersion string   `json:"image_version,omitempty"`
	BuiltAt      string   `json:"built_at"`
	Tags         []string `json:"tags,omitempty"`
	Skills       []string `json:"skills,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type Prepared struct {
	archive.Renderer
	Info
	Prompt, SkillsDir string
	Descriptors       []skill.Metadata
}

func describe(m archive.Manifest, tags ...string) Info {
	i := Info{Name: m.Name, Digest: m.Digest, ImageVersion: m.ImageVersion, BuiltAt: m.BuiltAt, Tags: tags}
	for _, s := range m.Skills {
		i.Skills = append(i.Skills, s.Name)
	}
	for _, c := range m.Capabilities {
		i.Capabilities = append(i.Capabilities, c.Name)
	}
	return i
}

func (s Store) shared() imgstore.Store { return imgstore.Store{Dir: s.Dir, Shared: true} }

func (s Store) Build(source, name string, tags []string) (Info, error) {
	return s.BuildContext(context.Background(), source, name, tags, nil)
}
func (s Store) BuildContext(ctx context.Context, source, name string, tags []string, progress func(build.Progress)) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if source == "" {
		return Info{}, diagnostickit.New("image.source_invalid", "Image source directory is required").WithField("source").WithHint("Choose the directory containing Tariboyfile.yaml.")
	}
	if err := paths.EnsureFormat(filepath.Dir(s.Dir)); err != nil {
		return Info{}, diagnostickit.New("image.access", "Cannot open image store").WithCause(err).WithHint("Check the base directory permissions and format.")
	}
	store := s.shared()
	r, err := build.BuildContext(ctx, build.Options{Progress: progress, SourceDir: source, Name: name, Tags: tags, Store: store, Tariboy: true})
	if err != nil {
		return Info{}, err
	}
	img, err := store.OpenDigest(r.Name, r.Digest)
	if err != nil {
		return Info{}, diagnostickit.New("image.verify_failed", "Cannot reopen published image").WithCause(err).WithHint("Inspect the image store before retrying.")
	}
	return describe(img.Manifest, r.Tags...), nil
}

func (s Store) open(ref string) (archive.Image, error) {
	if name, digest, ok := strings.Cut(ref, "@"); ok && name != "" {
		return s.shared().OpenDigest(name, digest)
	}
	if imgstore.ValidDigest(ref) {
		return s.shared().OpenDigest("", ref)
	}
	tag, err := imgstore.ParseRef(ref)
	if err != nil {
		return archive.Image{}, err
	}
	return s.shared().Open(tag)
}

func (s Store) Inspect(ref string) (Info, error) {
	img, err := s.open(ref)
	if err != nil {
		return Info{}, err
	}
	return describe(img.Manifest), nil
}

// List groups tags by digest without unpacking every archive.
func (s Store) List() ([]Info, error) {
	entries, err := s.shared().List()
	if err != nil {
		return nil, err
	}
	var images []Info
	indices := map[string]int{}
	for _, entry := range entries {
		key := entry.Name + "@" + entry.Digest
		i, ok := indices[key]
		if !ok {
			i = len(images)
			indices[key] = i
			images = append(images, Info{Name: entry.Name, Digest: entry.Digest, ImageVersion: entry.ImageVersion, BuiltAt: entry.BuiltAt})
		}
		images[i].Tags = append(images[i].Tags, entry.Tag)
	}
	return images, nil
}

func (s Store) Pin(ref, agentDir string) (Info, error) {
	img, err := s.open(ref)
	if err != nil {
		return Info{}, err
	}
	if err := imgstore.WriteSnapshot(filepath.Join(agentDir, "images"), img); err != nil {
		return Info{}, err
	}
	return describe(img.Manifest), nil
}

// Pinned returns verified metadata even after the shared tag moves or disappears.
func Pinned(agentDir, digest string) (Info, error) {
	img, err := imgstore.ReadSnapshot(filepath.Join(agentDir, "images"), digest)
	if err != nil {
		return Info{}, err
	}
	return describe(img.Manifest), nil
}

// Prepare restores a fresh copy between iterations, even if a harness modified
// the previous skill tree or the shared archive has since been pruned.
func Prepare(agentDir, digest string) (Prepared, error) {
	img, err := imgstore.ReadSnapshot(filepath.Join(agentDir, "images"), digest)
	if err != nil {
		return Prepared{}, err
	}
	renderer, err := img.Renderer()
	if err != nil {
		return Prepared{}, err
	}
	stage, err := os.MkdirTemp(agentDir, ".image-")
	if err != nil {
		return Prepared{}, err
	}
	defer os.RemoveAll(stage)
	if err := img.Unpack(stage); err != nil {
		return Prepared{}, err
	}
	target := filepath.Join(agentDir, "image")
	if err := os.RemoveAll(target); err != nil {
		return Prepared{}, err
	}
	if err := os.Rename(stage, target); err != nil {
		return Prepared{}, err
	}
	return Prepared{Info: describe(img.Manifest), Descriptors: img.Manifest.Skills, Renderer: renderer, Prompt: renderer.Render(nil), SkillsDir: filepath.Join(target, "skills")}, nil
}
