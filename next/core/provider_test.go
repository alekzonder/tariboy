package core

import (
	"context"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
)

type LibraryQuery = library.LibraryQuery
type ResourceFile = library.ResourceFile
type ResourceDraft = library.ResourceDraft
type ImageDraftRequest = library.ImageDraftRequest
type fixtureProvider struct {
	*library.Catalog
	r       *Runtime
	session *module.Session
}

func (r *Runtime) FixtureProvider() fixtureProvider {
	session := r.Services.host.Ready("sample")
	if session == nil {
		session = &module.Session{Context: context.Background(), Manifest: moduleproto.Manifest{Name: "sample", Permissions: moduleproto.Permissions{Methods: []string{threadPrepare, agentPrepare}}}}
		r.Services.host = &testModules{session: session}
	}
	return fixtureProvider{library.New(filepath.Join(r.opts.BaseDir, "modules", "sample", "data"), r.opts.Environment), r, session}
}
func (f fixtureProvider) Save(ctx context.Context, d ResourceDraft) (ResourceEntry, error) {
	entry, err := f.Catalog.Save(ctx, d)
	if err != nil || entry.Ref.Kind == "image-source" {
		return entry, err
	}
	in := prepareResource{entry.Ref, entry.Name, filepath.Join("library", entry.Ref.Path)}
	reg := f.r.moduleRegistry(f.session)
	for _, method := range []string{threadPrepare, agentPrepare} {
		if err := reg.Call(ctx, method, in, &entry.Ref); err != nil {
			return entry, err
		}
	}
	return entry, nil
}
func (f fixtureProvider) ImageFromThread(ctx context.Context, req ImageDraftRequest) (ResourceDraft, error) {
	env, err := f.r.moduleThreadResources(ctx, ThreadID{ID: req.ID})
	if err != nil {
		return ResourceDraft{}, err
	}
	return f.Draft(ctx, "sample", req, library.Environment(env))
}
func (f fixtureProvider) Build(ctx context.Context, ref ResourceRef, name, tag, expected string, noCache bool, progress func(ImageProgress)) (Image, error) {
	tree, err := f.Resolve(ctx, ref, LibraryQuery{})
	if err != nil {
		return Image{}, err
	}
	return f.r.buildModuleImage(ctx, f.session, moduleBuild{"library", ref.Path, name, tag, tree.Layers, expected, noCache}, progress)
}
