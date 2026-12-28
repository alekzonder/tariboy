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
func (s *Images) Pull(ctx context.Context, ref string) (Image, error) {
	return s.store.Pull(ctx, ref, nil)
}

// PullChecked verifies the reviewed local tag under the image publication lock.
func (s *Images) PullChecked(ctx context.Context, ref, expected string) (Image, error) {
	if expected != "" && !imgstore.ValidDigest(expected) {
		return Image{}, diagnostickit.New("image.invalid_digest", "Invalid local image digest")
	}
	return checkedTag(s.store.Pull(ctx, ref, &expected))
}

func checkedTag(img Image, err error) (Image, error) {
	if errors.Is(err, imgstore.ErrTagChanged) {
		return Image{}, diagnostickit.New("image.tag_changed", "Image tag already exists or changed").WithHint("Choose another tag or confirm the current digest.")
	}
	return img, err
}
