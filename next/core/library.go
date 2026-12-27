package core

import (
	"context"

	"github.com/alekzonder/tariboy/next/core/internal/library"
)

type ResourceRef = library.ResourceRef
type LibraryQuery = library.LibraryQuery
type LibraryPage = library.LibraryPage
type LibraryEntry = library.LibraryEntry
type LibrarySource = library.LibrarySource
type LibraryIssue = library.LibraryIssue

type Library struct {
	r       *Runtime
	catalog *library.Catalog
}

func newLibrary(r *Runtime) *Library {
	return &Library{r: r, catalog: library.New(r.opts.BaseDir, r.opts.Environment)}
}

func (l *Library) List(ctx context.Context, q LibraryQuery) (LibraryPage, error) {
	return l.catalog.List(ctx, q)
}
