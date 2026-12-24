package module

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

// Keep the executable hashes at their original offsets for CopyProgram.
func packageFiles(src, dest string, m moduleproto.Manifest) ([]byte, map[string]moduleproto.Asset, error) {
	digest, err := executables(src, dest, m)
	if err != nil || len(m.Assets) == 0 {
		return digest, nil, err
	}
	root, err := moduleproto.OpenPackageRoot(src)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	var dst *os.Root
	if dest != "" {
		dst, err = moduleproto.OpenPackageRoot(dest)
		if err != nil {
			return nil, nil, err
		}
		defer dst.Close()
		if err := dst.Mkdir("assets", 0700); err != nil {
			return nil, nil, err
		}
	}
	assets := make(map[string]moduleproto.Asset, len(m.Assets))
	for _, kind := range slices.Sorted(maps.Keys(m.Assets)) {
		records, err := moduleproto.CopyAssets(root, dst, kind)
		if err != nil {
			return nil, nil, err
		}
		digest = append(digest, records...)
		assets[kind] = moduleproto.Asset{Name: m.Name, Version: m.Version, Dir: filepath.Join(src, m.Assets[kind]), Digest: fmt.Sprintf("%x", sha256.Sum256(records))}
	}
	return digest, assets, nil
}

// Assets returns only verified local descriptors. A damaged package cannot hide its peers.
func (h *Host) Assets(ctx context.Context, caller, kind string, logger *slog.Logger) ([]moduleproto.Asset, error) {
	h.mu.Lock()
	installations := maps.Clone(h.installations)
	h.mu.Unlock()
	list, err := h.List(ctx)
	if err != nil {
		return nil, err
	}
	visible := func(info Info) bool {
		m := info.Manifest
		return info.Enabled && m.Assets[kind] != "" && (m.Name == caller || !slices.Contains(m.PrivateAssets, kind))
	}
	verified := map[string]moduleproto.Asset{}
	for _, info := range list {
		m := info.Manifest
		if !visible(info) {
			continue
		}
		assets, err := h.verifyPackage(ctx, m)
		if err != nil {
			logger.Warn("module assets unavailable", "module", m.Name, "err", err)
			continue
		}
		verified[m.Name] = assets[kind]
	}
	// A module may have been disabled or replaced under the same name and version.
	current, err := h.List(ctx)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := []moduleproto.Asset{}
	for _, info := range current {
		m := info.Manifest
		if !visible(info) || installations[m.Name] != h.installations[m.Name] {
			continue
		}
		if asset, ok := verified[m.Name]; ok && asset.Version == m.Version {
			out = append(out, asset)
		}
	}
	return out, ctx.Err()
}

// InstalledAsset verifies a local installation without starting Core, migrating
// the database or requiring an enabled provider.
func InstalledAsset(ctx context.Context, base, name, kind string) (moduleproto.Asset, error) {
	var zero moduleproto.Asset
	if !filepath.IsAbs(base) || !moduleproto.ValidName(name) {
		return zero, errors.New("invalid module location")
	}
	if err := checkDir(base); err != nil {
		return zero, err
	}
	path := filepath.Join(base, "core.db")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return zero, errors.New("missing or invalid core database")
	}
	if err := paths.EnsureFormat(base); err != nil {
		return zero, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return zero, err
	}
	defer db.Close()
	h := Host{store: &storage.Store{DB: db}, root: filepath.Join(base, "modules")}
	item, err := h.Inspect(ctx, name)
	if err != nil {
		return zero, err
	}
	if item.Manifest.Assets[kind] == "" {
		return zero, errors.New("undeclared asset")
	}
	assets, err := h.verifyPackage(ctx, item.Manifest)
	return assets[kind], err
}
