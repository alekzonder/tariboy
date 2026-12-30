package main

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func inventory(ctx context.Context, q library.InventoryQuery) (library.Inventory, error) {
	var out library.Inventory
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil {
		return out, nil
	}
	err := peer.Call(ctx, "core.harness.inventory", q, &out)
	return out, err
}

func localImages(ctx context.Context) ([]imgstore.Entry, error) {
	var entries []imgstore.Entry
	peer := rpckit.PeerFromContext(ctx)
	if peer == nil {
		return nil, nil
	}
	var images []struct {
		Name, Digest string
		Tags         []string
	}
	if err := peer.Call(ctx, "core.image.list", struct{}{}, &images); err != nil {
		return nil, err
	}
	for _, img := range images {
		for _, tag := range img.Tags {
			entries = append(entries, imgstore.Entry{Name: img.Name, Digest: img.Digest, Tag: tag})
		}
	}
	return entries, nil
}

type selection struct {
	Ref   library.ResourceRef `json:"ref"`
	Agent bool                `json:"agent,omitempty"`
}

func (s *server) prepare(ctx context.Context, in selection) (library.ResourceRef, error) {
	var out library.ResourceRef
	tree, err := s.Resolve(ctx, in.Ref, library.LibraryQuery{})
	if err != nil {
		return out, err
	}
	dir, err := filepath.Rel(s.root, tree.Dir)
	if err != nil || !filepath.IsLocal(dir) {
		return out, errors.New("copy this external resource to My Library before attaching it")
	}
	method := "core.thread.prepare"
	if in.Agent {
		method = "core.agent.prepare"
	}
	err = rpckit.PeerFromContext(ctx).Call(ctx, method, map[string]any{"name": tree.Entry.Name, "directory": dir, "ref": in.Ref}, &out)
	return out, err
}

func (s *server) draft(ctx context.Context, req library.ImageDraftRequest) (library.ResourceDraft, error) {
	var env library.Environment
	if err := rpckit.PeerFromContext(ctx).Call(ctx, "core.thread.resources", map[string]string{"id": req.ID}, &env); err != nil {
		return library.ResourceDraft{}, err
	}
	return s.Draft(ctx, manifest.Name, req, env)
}

type buildInput struct {
	Ref           library.ResourceRef `json:"ref"`
	Name          string              `json:"name"`
	Tag           string              `json:"tag"`
	ReplaceDigest string              `json:"replace_digest,omitempty"`
	NoCache       bool                `json:"no_cache,omitempty"`
}
type buildResult struct {
	Digest string `json:"digest"`
}

func (s *server) build(ctx context.Context, in buildInput) (buildResult, error) {
	if in.Ref.Kind != "image-source" {
		return buildResult{}, errors.New("expected image source")
	}
	unlock, err := s.Registry.Lock(ctx)
	if err != nil {
		return buildResult{}, err
	}
	defer unlock()
	tree, err := s.Resolve(ctx, in.Ref, library.LibraryQuery{})
	if err != nil || len(tree.Layers) == 0 {
		return buildResult{}, errors.New("invalid image source")
	}
	root, err := filepath.Rel(s.root, tree.StoreRoot)
	if err != nil || !filepath.IsLocal(root) {
		return buildResult{}, errors.New("copy this external image source to My Library before building it")
	}
	if err := moduleproto.Report(ctx, "build", 0, 1); err != nil {
		return buildResult{}, err
	}
	var out buildResult
	err = rpckit.PeerFromContext(ctx).Call(ctx, "core.image.build", map[string]any{
		"root": root, "directory": in.Ref.Path, "layers": tree.Layers,
		"name": in.Name, "tag": in.Tag, "replace_digest": in.ReplaceDigest, "no_cache": in.NoCache,
	}, &out)
	return out, err
}
