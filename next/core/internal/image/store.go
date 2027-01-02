// Package image connects the shared image store to agents.
package image

import (
	"context"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	srcpkg "github.com/alekzonder/tariboy/next/libs/imagekit/source"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
)

type Store struct{ Dir string }

type MCPInfo struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

type Info struct {
	Name         string    `json:"name"`
	Digest       string    `json:"digest"`
	BuiltAt      string    `json:"built_at"`
	Tags         []string  `json:"tags,omitempty"`
	Skills       []string  `json:"skills,omitempty"`
	Capabilities []string  `json:"capabilities,omitempty"`
	MCP          []MCPInfo `json:"mcp,omitempty"`
}

type Prepared struct {
	archive.Renderer
	Info
	SnapshotDir string
	SkillsDir   string
	Servers     []archive.MCPServer
	Descriptors []skill.Metadata
}

func describe(m archive.Manifest, tags ...string) Info {
	if len(tags) == 0 && m.Tag != "" {
		tags = []string{m.Tag}
	}
	i := Info{Name: m.Name, Digest: m.Digest, BuiltAt: m.BuiltAt, Tags: tags}
	for _, s := range m.Skills {
		i.Skills = append(i.Skills, s.Name)
	}
	for _, c := range m.Capabilities {
		i.Capabilities = append(i.Capabilities, c.Name)
	}
	for _, server := range m.MCP {
		i.MCP = append(i.MCP, MCPInfo{Name: server.Name, Command: server.Command})
	}
	return i
}

func (s Store) shared() imgstore.Store {
	return imgstore.Store{Dir: s.Dir, Shared: true, RegistryAuth: s.registryAuth}
}

func (s Store) Build(source, name string, tags []string) (Info, error) {
	return s.BuildContext(context.Background(), source, name, tags, false, nil)
}
func (s Store) BuildContext(ctx context.Context, source, name string, tags []string, noCache bool, progress func(build.Progress)) (Info, error) {
	return s.BuildSource(ctx, build.Options{
		NoCache: noCache, Progress: progress, SourceDir: source, Name: name, Tags: tags,
		Resolver: &srcpkg.Resolver{Home: paths.Home(filepath.Dir(s.Dir))},
	}, nil)
}
func (s Store) BuildSource(ctx context.Context, opts build.Options, expected *string) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if opts.SourceDir == "" {
		return Info{}, diagnostickit.New("image.source_invalid", "Image source directory is required").WithField("source").WithHint("Choose the directory containing Tariboyfile.yaml.")
	}
	if err := paths.EnsureFormat(filepath.Dir(s.Dir)); err != nil {
		return Info{}, diagnostickit.New("image.access", "Cannot open image store").WithCause(err).WithHint("Check the base directory permissions and format.")
	}
	store := s.shared()
	store.ExpectedTagDigest = expected
	opts.Store, opts.Tariboy = store, true
	r, err := build.BuildContext(ctx, opts)
	if err != nil {
		return Info{}, err
	}
	img, err := store.OpenDigest(r.Name, r.Digest)
	if err != nil {
		return Info{}, diagnostickit.New("image.verify_failed", "Cannot reopen published image").WithCause(err).WithHint("Inspect the image store before retrying.")
	}
	return describe(img.Manifest, r.Tags...), nil
}

func (s Store) Push(ctx context.Context, ref, target string) (Info, error) {
	img, err := s.shared().Push(ctx, ref, target)
	if err != nil {
		return Info{}, err
	}
	return describe(img.Manifest), nil
}

func (s Store) Pull(ctx context.Context, ref string, expected *string) (Info, error) {
	store := s.shared()
	store.ExpectedTagDigest = expected
	img, err := store.Pull(ctx, ref)
	if err != nil {
		return Info{}, err
	}
	return describe(img.Manifest), nil
}

func (s Store) Inspect(ref string) (Info, error) {
	img, err := s.shared().OpenReference(ref)
	if err != nil {
		return Info{}, err
	}
	return describe(img.Manifest), nil
}

// List groups tags by digest without reading snapshots.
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
			images = append(images, Info{Name: entry.Name, Digest: entry.Digest, BuiltAt: entry.BuiltAt})
		}
		images[i].Tags = append(images[i].Tags, entry.Tag)
	}
	return images, nil
}

// Prepare verifies the assigned snapshot without resolving a mutable tag.
func (s Store) Prepare(digest string) (Prepared, error) {
	store := s.shared()
	img, err := store.OpenDigest("", digest)
	if err != nil {
		return Prepared{}, diagnostickit.New("image.verify_failed", "Cannot verify the assigned image").WithCause(err).WithHint("Rebuild or pull the assigned digest to restore its snapshot.")
	}
	renderer, err := img.Renderer()
	if err != nil {
		return Prepared{}, err
	}
	snapshot := store.SnapshotDir(digest)
	return Prepared{
		Info: describe(img.Manifest), Renderer: renderer, SnapshotDir: snapshot,
		Descriptors: img.Manifest.Skills, SkillsDir: filepath.Join(snapshot, "skills"),
		Servers: img.Manifest.MCP,
	}, nil
}
