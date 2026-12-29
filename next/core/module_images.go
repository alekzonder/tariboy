package core

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

type moduleResources struct {
	CWD      string          `json:"cwd"`
	Digest   string          `json:"digest"`
	Added    []ResourceEntry `json:"added"`
	Native   []ResourceEntry `json:"native"`
	Included []ResourceEntry `json:"included"`
}

func (r *Runtime) moduleThreadResources(ctx context.Context, p ThreadID) (moduleResources, error) {
	t, err := r.Threads.Get(ctx, p.ID)
	if err != nil {
		return moduleResources{}, err
	}
	e, err := r.Threads.Environment(ctx, t.ID)
	// Native server metadata requires the separate inventory grant.
	e.Native = slices.DeleteFunc(e.Native, func(e ResourceEntry) bool { return e.Ref.Kind == "mcp" })
	return moduleResources{t.CWD, t.Digest, e.Added, e.Native, e.Included}, err
}

type moduleBuild struct {
	Root          string   `json:"root"`
	Directory     string   `json:"directory"`
	Name          string   `json:"name"`
	Tag           string   `json:"tag"`
	Layers        []string `json:"layers"`
	ReplaceDigest string   `json:"replace_digest,omitempty"`
	NoCache       bool     `json:"no_cache,omitempty"`
}

func (r *Runtime) moduleBuild(owner *module.Session) func(context.Context, moduleBuild) (Image, error) {
	return func(ctx context.Context, p moduleBuild) (Image, error) {
		return r.buildModuleImage(ctx, owner, p, nil)
	}
}

func (r *Runtime) buildModuleImage(ctx context.Context, owner *module.Session, p moduleBuild, progress func(ImageProgress)) (Image, error) {
	if !filepath.IsLocal(p.Root) || !filepath.IsLocal(p.Directory) || len(p.Layers) == 0 || imgstore.CheckName(p.Name) != nil || imgstore.CheckTag(p.Tag) != nil || p.ReplaceDigest != "" && !imgstore.ValidDigest(p.ReplaceDigest) {
		return Image{}, harnesskit.ErrInvalid
	}
	root := filepath.Join(r.opts.BaseDir, "modules", owner.Manifest.Name, "data", p.Root)
	dir := filepath.Join(root, p.Directory)
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return Image{}, harnesskit.ErrInvalid
	}
	opts := build.Options{
		Progress: progress, SourceDir: dir, StoreRoot: root, ReviewedLayers: p.Layers,
		Name: p.Name, Tags: []string{p.Tag}, NoCache: p.NoCache,
		VerifySource: func() error {
			layers, err := build.StoreInputs(ctx, root, dir)
			if err != nil || !slices.Equal(layers, p.Layers) || !rpckit.Authorized(ctx) {
				return errUnavailable
			}
			return nil
		},
	}
	return checkedTag(r.Images.store.BuildSource(ctx, opts, &p.ReplaceDigest))
}
