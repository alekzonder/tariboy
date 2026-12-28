package core

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/core/internal/library"
	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const (
	threadPrepare = "core.thread.prepare"
	agentPrepare  = "core.agent.prepare"
)

type prepareResource struct {
	Ref       ResourceRef `json:"ref"`
	Name      string      `json:"name"`
	Directory string      `json:"directory"`
}

func preparationKey(method string, ref ResourceRef) string {
	data, _ := json.Marshal(ref)
	return method + string(data)
}

var errUnavailable = errors.New("resource unavailable or revision changed")

func readPrepared(ctx context.Context, p module.PreparedResource, ref ResourceRef) (library.Tree, error) {
	tree, err := library.Pinned(ctx, p.Directory, LibraryEntry{Ref: ref, Name: p.Name})
	if err != nil || tree.Entry.Ref != ref {
		return library.Tree{}, errUnavailable
	}
	return tree, nil
}

// Only the operator can commit a prepared selection or approve MCP execution.
func (r *Runtime) prepareResource(session *module.Session, method string) func(context.Context, prepareResource) (ResourceRef, error) {
	return func(ctx context.Context, in prepareResource) (ResourceRef, error) {
		ref := in.Ref
		if ref.Kind != "skill" && ref.Kind != "mcp" || ref.SourceID == "" || !filepath.IsLocal(ref.Path) ||
			!filepath.IsLocal(in.Directory) || in.Directory == "." || filepath.Clean(in.Directory) != in.Directory ||
			len(ref.SourceID)+len(ref.Path)+len(in.Directory)+len(in.Name) > 8192 || harnesskit.SensitiveText(ref.SourceID+ref.Path) {
			return ResourceRef{}, harnesskit.ErrInvalid
		}
		name := session.Manifest.Name
		if r.Services.host.Ready(name) != session || !rpckit.Authorized(ctx) {
			return ResourceRef{}, errUnavailable
		}
		ref.SourceID = "module:" + name + ":" + ref.SourceID
		p := module.PreparedResource{Key: preparationKey(method, ref), Name: in.Name, Directory: filepath.Join(r.opts.BaseDir, "modules", name, "data", in.Directory)}
		if _, err := readPrepared(ctx, p, ref); err != nil {
			return ResourceRef{}, err
		}
		session.ResourcesMu.Lock()
		defer session.ResourcesMu.Unlock()
		if r.Services.host.Ready(name) != session || !rpckit.Authorized(ctx) {
			return ResourceRef{}, errUnavailable
		}
		session.Resources = slices.DeleteFunc(session.Resources, func(old module.PreparedResource) bool { return old.Key == p.Key })
		if len(session.Resources) >= 1024 {
			session.Resources = slices.Delete(session.Resources, 0, 1)
		}
		session.Resources = append(session.Resources, p)
		return ref, nil
	}
}

func (s *Threads) resolveAddition(ctx context.Context, t Thread, ref ResourceRef) (library.Tree, error) {
	rest, provided := strings.CutPrefix(ref.SourceID, "module:")
	if !provided {
		if s.r.Library == nil {
			return library.Tree{}, harnesskit.ErrUnsupported
		}
		return s.r.Library.catalog.Resolve(ctx, ref, LibraryQuery{CWD: t.CWD})
	}
	name, _, ok := strings.Cut(rest, ":")
	if !ok || !moduleproto.ValidName(name) {
		return library.Tree{}, errUnavailable
	}
	method := threadPrepare
	if t.Agent != "" {
		method = agentPrepare
	}
	session := s.r.Services.host.Ready(name)
	if session == nil || !slices.Contains(session.Manifest.Permissions.Methods, method) {
		return library.Tree{}, errUnavailable
	}
	key := preparationKey(method, ref)
	session.ResourcesMu.Lock()
	i := slices.IndexFunc(session.Resources, func(p module.PreparedResource) bool { return p.Key == key })
	if i < 0 {
		session.ResourcesMu.Unlock()
		return library.Tree{}, errUnavailable
	}
	p := session.Resources[i]
	session.ResourcesMu.Unlock()
	tree, err := readPrepared(ctx, p, ref)
	if s.r.Services.host.Ready(name) != session {
		return library.Tree{}, errUnavailable
	}
	return tree, err
}
