package imgstore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const (
	maxExpanded   = 256 << 20
	maxCompressed = 64 << 20
	maxMetadata   = 2 << 20
	roleLabel     = "io.tariboy.agent.v1.manifest-sha256"
)

func hash(data []byte) v1.Hash {
	return v1.Hash{Algorithm: "sha256", Hex: fmt.Sprintf("%x", sha256.Sum256(data))}
}
func (s Store) blob(d string) string { return filepath.Join(s.Dir, "blobs", "sha256", d) }

func (s Store) readBlob(d string, limit int64) ([]byte, error) {
	if !ValidDigest(d) {
		return nil, errors.New("invalid blob digest")
	}
	f, err := os.Open(s.blob(d))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit || hash(b).Hex != d {
		return nil, fmt.Errorf("invalid OCI blob sha256:%s", d)
	}
	return b, nil
}

func (s Store) put(data []byte, media types.MediaType) (v1.Descriptor, error) {
	desc := v1.Descriptor{Digest: hash(data), MediaType: media, Size: int64(len(data))}
	if _, err := s.readBlob(desc.Digest.Hex, desc.Size); err == nil {
		return desc, nil
	}
	return desc, WriteFileAtomic(s.blob(desc.Digest.Hex), data)
}

func (s Store) metadata(d string) (v1.Manifest, v1.ConfigFile, error) {
	var m v1.Manifest
	var cfg v1.ConfigFile
	raw, err := s.readBlob(d, maxMetadata)
	if err != nil {
		return m, cfg, err
	}
	if err = decodeManifest(raw, &m); err != nil {
		return m, cfg, err
	}
	config, err := s.readBlob(m.Config.Digest.Hex, m.Config.Size)
	if err != nil {
		return m, cfg, err
	}
	if int64(len(config)) != m.Config.Size || json.Unmarshal(config, &cfg) != nil || cfg.OS != "linux" || cfg.Architecture != "amd64" || cfg.RootFS.Type != "layers" || len(cfg.RootFS.DiffIDs) != len(m.Layers) || !ValidDigest(cfg.Config.Labels[roleLabel]) {
		return m, cfg, errors.New("expected Tariboy OCI agent config")
	}
	return m, cfg, nil
}

func decodeManifest(raw []byte, m *v1.Manifest) error {
	if len(raw) > maxMetadata || json.Unmarshal(raw, m) != nil || m.SchemaVersion != 2 || m.MediaType != types.OCIManifestSchema1 || len(m.Layers) == 0 || len(m.Layers) > 64 || m.Config.MediaType != types.OCIConfigJSON || m.Config.Size > maxMetadata {
		return errors.New("invalid OCI agent manifest")
	}
	var total int64
	for _, desc := range append(slices.Clone(m.Layers), m.Config) {
		if desc.Digest.Algorithm != "sha256" || !ValidDigest(desc.Digest.Hex) || desc.Size <= 0 || desc.Size > maxCompressed-total || len(desc.URLs) != 0 || len(desc.Data) != 0 {
			return errors.New("invalid or oversized OCI descriptor")
		}
		total += desc.Size
	}
	for _, desc := range m.Layers {
		if desc.MediaType != types.OCILayer {
			return errors.New("expected gzip OCI layer")
		}
	}
	return nil
}

// localImage provides go-containerregistry with verified blobs without maintaining a second tag index.
type localImage struct {
	store    Store
	digest   string
	manifest v1.Manifest
}

func (i localImage) RawManifest() ([]byte, error) { return i.store.readBlob(i.digest, maxMetadata) }
func (i localImage) RawConfigFile() ([]byte, error) {
	return i.store.readBlob(i.manifest.Config.Digest.Hex, maxMetadata)
}
func (i localImage) MediaType() (types.MediaType, error) { return types.OCIManifestSchema1, nil }
func (i localImage) LayerByDigest(h v1.Hash) (partial.CompressedLayer, error) {
	for _, l := range i.manifest.Layers {
		if l.Digest == h {
			return localLayer{i.store, l}, nil
		}
	}
	return nil, ErrNotFound
}

type localLayer struct {
	store Store
	desc  v1.Descriptor
}

func (l localLayer) Digest() (v1.Hash, error)            { return l.desc.Digest, nil }
func (l localLayer) Size() (int64, error)                { return l.desc.Size, nil }
func (l localLayer) MediaType() (types.MediaType, error) { return types.OCILayer, nil }
func (l localLayer) Compressed() (io.ReadCloser, error) {
	b, err := l.store.readBlob(l.desc.Digest.Hex, l.desc.Size)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) != l.desc.Size {
		return nil, errors.New("OCI layer size mismatch")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s Store) PublishOCI(ctx context.Context, img archive.Image, tags []string, source, fp, parentDigest string, noCache bool) (string, []string, error) {
	if err := checkPublish(img.Manifest.Name, tags); err != nil {
		return "", nil, err
	}
	if err := paths.CheckImagesDir(s.Dir); err != nil {
		return "", nil, err
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	d, err := s.assemble(ctx, img, parentDigest, noCache)
	if err != nil {
		return "", nil, err
	}
	if err = s.materialize(ctx, d); err != nil {
		return "", nil, err
	}
	var rec *sourceRecord
	if fp != "" {
		rec = &sourceRecord{Fingerprint: fp, Digest: d, Source: source}
	}
	moved, err := s.publish(ctx, img.Manifest.Name, d, tags, true, rec)
	return d, moved, err
}

func (s Store) assemble(ctx context.Context, img archive.Image, parent string, noCache bool) (string, error) {
	m := v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1}
	cfg := v1.ConfigFile{Architecture: "amd64", OS: "linux", RootFS: v1.RootFS{Type: "layers"}}
	var base archive.Image
	if parent != "" {
		var err error
		if base, err = s.OpenDigest("", parent); err != nil {
			return "", err
		}
		pm, pc, err := s.metadata(parent)
		if err != nil {
			return "", err
		}
		m.Layers = pm.Layers
		cfg.RootFS.DiffIDs = pc.RootFS.DiffIDs
	}
	layers := delta(base, img)
	for _, files := range layers {
		if len(files) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		desc, diff, err := s.pack(files, noCache)
		if err != nil {
			return "", err
		}
		m.Layers = append(m.Layers, desc)
		cfg.RootFS.DiffIDs = append(cfg.RootFS.DiffIDs, diff)
	}
	for _, file := range img.Members {
		if file.Name == "manifest.json" {
			cfg.Config.Labels = map[string]string{roleLabel: hash(file.Body).Hex}
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	if m.Config, err = s.put(raw, types.OCIConfigJSON); err != nil {
		return "", err
	}
	raw, err = json.Marshal(m)
	if err != nil {
		return "", err
	}
	desc, err := s.put(raw, types.OCIManifestSchema1)
	return desc.Digest.Hex, err
}

// Keep changed trees whole. Opaque directories mask obsolete inherited files.
func delta(base, img archive.Image) [3][]archive.Member {
	var layers [3][]archive.Member
	trees := map[string]string{}
	for _, sk := range base.Manifest.Skills {
		trees[sk.ArchiveRoot] = sk.TreeSHA256
	}
	for _, srv := range base.Manifest.MCP {
		trees[srv.ArchiveRoot] = srv.TreeSHA256
	}
	appendTree := func(layer int, root, hash string) {
		if old, ok := trees[root]; ok {
			if old == hash {
				return
			}
			layers[layer] = append(layers[layer], archive.Member{Name: root + "/.wh..wh..opq", Mode: 0600})
		}
		for _, file := range img.Members {
			if strings.HasPrefix(file.Name, root+"/") {
				layers[layer] = append(layers[layer], file)
			}
		}
	}
	for _, sk := range img.Manifest.Skills {
		appendTree(0, sk.ArchiveRoot, sk.TreeSHA256)
	}
	for _, srv := range img.Manifest.MCP {
		appendTree(1, srv.ArchiveRoot, srv.TreeSHA256)
	}
	previous := map[string][]byte{}
	for _, f := range base.Members {
		previous[f.Name] = f.Body
	}
	for _, f := range img.Members {
		if strings.HasPrefix(f.Name, "skills/") || strings.HasPrefix(f.Name, "mcp/") {
			continue
		}
		if body, ok := previous[f.Name]; ok && bytes.Equal(body, f.Body) {
			continue
		}
		layers[2] = append(layers[2], f)
	}
	return layers
}

func (s Store) pack(files []archive.Member, noCache bool) (v1.Descriptor, v1.Hash, error) {
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	slices.SortFunc(files, func(a, b archive.Member) int { return strings.Compare(a.Name, b.Name) })
	for _, file := range files {
		h := tar.Header{Name: "tariboy/" + file.Name, Size: int64(len(file.Body)), Mode: file.Mode, Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(&h); err != nil {
			return v1.Descriptor{}, v1.Hash{}, err
		}
		if _, err := tw.Write(file.Body); err != nil {
			return v1.Descriptor{}, v1.Hash{}, err
		}
	}
	if err := tw.Close(); err != nil {
		return v1.Descriptor{}, v1.Hash{}, err
	}
	diff := hash(raw.Bytes())
	key := filepath.Join(s.Dir, "cache", "gzip-v1", diff.Hex)
	if !noCache {
		if data, err := os.ReadFile(key); err == nil {
			if cached, err := s.readBlob(string(data), maxCompressed); err == nil {
				return v1.Descriptor{Digest: hash(cached), Size: int64(len(cached)), MediaType: types.OCILayer}, diff, nil
			}
		}
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := raw.WriteTo(gz); err != nil {
		return v1.Descriptor{}, diff, err
	}
	if err := gz.Close(); err != nil {
		return v1.Descriptor{}, diff, err
	}
	desc, err := s.put(buf.Bytes(), types.OCILayer)
	if err == nil {
		err = WriteFileAtomic(key, []byte(desc.Digest.Hex))
	}
	return desc, diff, err
}

// Cached checks both the execution tree and the compressed layers needed by push and inheritance.
func (s Store) Cached(ctx context.Context, d string) bool {
	if _, err := s.OpenDigest("", d); err != nil {
		return false
	}
	m, _, err := s.metadata(d)
	if err != nil {
		return false
	}
	for _, l := range m.Layers {
		if ctx.Err() != nil {
			return false
		}
		if b, err := s.readBlob(l.Digest.Hex, l.Size); err != nil || int64(len(b)) != l.Size {
			return false
		}
	}
	return true
}
