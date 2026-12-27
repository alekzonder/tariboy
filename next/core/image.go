package core

import (
	"context"
	"errors"

	"github.com/alekzonder/tariboy/next/core/internal/image"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

type ImageProgress = build.Progress

type Image = image.Info
type Images struct{ store image.Store }

func (s *Images) Build(source, name string, tags []string) (Image, error) {
	return s.store.Build(source, name, tags)
}
func (s *Images) BuildContext(ctx context.Context, source, name string, tags []string, noCache bool, progress func(ImageProgress)) (Image, error) {
	return s.store.BuildContext(ctx, source, name, tags, noCache, progress)
}
func (s *Images) Inspect(ref string) (Image, error) { return s.store.Inspect(ref) }
func (s *Images) List() ([]Image, error)            { return s.store.List() }

func (s *Images) Push(ctx context.Context, ref, target string) (Image, error) {
	return s.store.Push(ctx, ref, target)
}
func (s *Images) Pull(ctx context.Context, ref string) (Image, error) { return s.store.Pull(ctx, ref) }

// Build resolves a Library reference under the same lock as Store edits.
// imagekit confines inherited sources and all entries to the owning Store.
func (l *Library) Build(ctx context.Context, ref ResourceRef, name, tag, expected string, noCache bool, progress func(ImageProgress)) (Image, error) {
	if ref.Kind != "image-source" || imgstore.CheckName(name) != nil || imgstore.CheckTag(tag) != nil || expected != "" && !imgstore.ValidDigest(expected) {
		return Image{}, errors.New("invalid library build parameters")
	}
	unlock, err := l.catalog.Registry.Lock(ctx)
	if err != nil {
		return Image{}, err
	}
	defer unlock()
	tree, err := l.catalog.Resolve(ctx, ref, LibraryQuery{})
	if err != nil {
		return Image{}, err
	}
	if len(tree.Layers) == 0 {
		return Image{}, diagnostickit.New("image.source_invalid", "Cannot verify the image dependencies").WithHint("Check local files and use a pinned digest for a prebuilt parent.")
	}
	opts := build.Options{
		ReviewedLayers: tree.Layers,
		SourceDir:      tree.Dir,
		StoreRoot:      tree.StoreRoot,
		Name:           name,
		Tags:           []string{tag},
		NoCache:        noCache,
		Progress:       progress,
		VerifySource: func() error {
			_, err := l.catalog.Resolve(ctx, ref, LibraryQuery{})
			return err
		},
	}
	img, err := l.r.Images.store.BuildSource(ctx, opts, &expected)
	if errors.Is(err, imgstore.ErrTagChanged) {
		return Image{}, diagnostickit.New("image.tag_changed", "Image tag already exists or changed").WithHint("Choose another tag or confirm the current digest.")
	}
	return img, err
}
