package core

import (
	"context"

	"github.com/alekzonder/tariboy/next/core/internal/image"
	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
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
