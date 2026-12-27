package core

import (
	"context"
	"errors"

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

type SourceInput = library.SourceInput
type SourceID = library.SourceID
type ResourceFile = library.ResourceFile
type ResourceDraft = library.ResourceDraft
type CopyRequest = library.CopyRequest
type ResourceDetail = library.ResourceDetail
type FileChange = library.FileChange
type CommitRequest = library.CommitRequest
type PushRequest = library.PushRequest
type PublishResult = library.PublishResult

func (l *Library) AddSource(ctx context.Context, in SourceInput) (LibrarySource, error) {
	return l.catalog.AddSource(ctx, in)
}

func (l *Library) Refresh(ctx context.Context, in SourceID) (LibrarySource, error) {
	return l.catalog.Refresh(ctx, in)
}

func (l *Library) RemoveSource(ctx context.Context, in SourceID) (LibrarySource, error) {
	return l.catalog.RemoveSource(ctx, in)
}

func (l *Library) Inspect(ctx context.Context, in ResourceRef) (ResourceDetail, error) {
	return l.catalog.Inspect(ctx, in)
}

func (l *Library) Save(ctx context.Context, in ResourceDraft) (LibraryEntry, error) {
	return l.catalog.Save(ctx, in)
}

func (l *Library) Copy(ctx context.Context, in CopyRequest) (LibraryEntry, error) {
	return l.catalog.Copy(ctx, in)
}

func (l *Library) Commit(ctx context.Context, in CommitRequest) (PublishResult, error) {
	return l.catalog.Commit(ctx, in)
}

func (l *Library) Push(ctx context.Context, in PushRequest) (PublishResult, error) {
	return l.catalog.Push(ctx, in)
}

type ImageDraftRequest struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Instructions string        `json:"instructions,omitempty"`
	Resources    []ResourceRef `json:"resources,omitempty"`
}

// ImageFromThread uses an explicit selection. Thread settings, conversation
// history, permissions and native paths never enter the manifest.
func (l *Library) ImageFromThread(ctx context.Context, req ImageDraftRequest) (ResourceDraft, error) {
	t, err := l.r.Threads.Get(ctx, req.ID)
	if err != nil {
		return ResourceDraft{}, err
	}
	env, err := l.r.Threads.Environment(ctx, t.ID)
	if err != nil {
		return ResourceDraft{}, err
	}
	entries := map[ResourceRef]LibraryEntry{}
	for _, e := range env.Added {
		entries[e.Ref] = e
	}
	native := map[ResourceRef]bool{}
	for _, e := range env.Native {
		entries[e.Ref] = e
		native[e.Ref] = true
	}
	var selected []library.Tree
	for _, ref := range req.Resources {
		entry, ok := entries[ref]
		if !ok {
			return ResourceDraft{}, errors.New("resource is not in this thread")
		}
		delete(entries, ref)
		var tree library.Tree
		if native[ref] {
			tree, err = l.catalog.Resolve(ctx, ref, LibraryQuery{CWD: t.CWD})
		} else {
			tree, err = l.r.Threads.pinnedTree(ctx, t.ID, entry)
		}
		if err != nil {
			return ResourceDraft{}, err
		}
		selected = append(selected, tree)
	}
	return library.ImageDraft(req.Name, req.Instructions, t.Digest, env.Included, selected)
}
