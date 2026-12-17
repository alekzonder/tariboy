package core

import "github.com/alekzonder/tariboy/next/core/internal/image"

type Image = image.Info
type Images struct{ store image.Store }

func (s *Images) Build(source, name string, tags []string) (Image, error) {
	return s.store.Build(source, name, tags)
}
func (s *Images) Inspect(ref string) (Image, error) { return s.store.Inspect(ref) }
func (s *Images) List() ([]Image, error)            { return s.store.List() }
