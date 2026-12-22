package imgstore

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/partial"
)

func verifyTree(files []archive.Member, cfg v1.ConfigFile) (archive.Image, error) {
	for _, f := range files {
		if f.Name == "manifest.json" && hash(f.Body).Hex != cfg.Config.Labels[roleLabel] {
			return archive.Image{}, errors.New("agent manifest digest mismatch")
		}
	}
	return archive.Validate(files)
}

// Validate even hidden members before flattening. Limit decompression across all layers.
func checkLayer(l localLayer, expected v1.Hash, remaining *int64) error {
	r, err := l.Compressed()
	if err != nil {
		return err
	}
	defer r.Close()
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: gz, N: *remaining + 1}
	digester := sha256.New()
	stream := io.TeeReader(limited, digester)
	tr := tar.NewReader(stream)
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err = checkEntry(h); err != nil {
			return err
		}
		if seen[h.Name] || len(seen) >= 8192 {
			return errors.New("duplicate or excessive OCI layer entries")
		}
		seen[h.Name] = true
	}
	if _, err = io.Copy(io.Discard, stream); err != nil {
		return err
	}
	*remaining = limited.N - 1
	if *remaining < 0 || expected.Algorithm != "sha256" || fmt.Sprintf("%x", digester.Sum(nil)) != expected.Hex {
		return errors.New("invalid or oversized OCI layer diff")
	}
	return nil
}

func checkEntry(h *tar.Header) error {
	n, ok := strings.CutPrefix(h.Name, "tariboy/")
	if !ok || path.Clean(n) != n || strings.Contains(n, "\\") || !filepath.IsLocal(n) || len(n) > 512 || h.Typeflag != tar.TypeReg || h.Linkname != "" || h.Mode != 0600 && h.Mode != 0700 {
		return errors.New("unsafe OCI layer entry")
	}
	tree := strings.HasPrefix(n, "skills/") || strings.HasPrefix(n, "mcp/")
	if n != "manifest.json" && n != "prompt/template.json" && !strings.HasPrefix(n, "prompt/layers/") && !tree {
		return errors.New("unexpected agent image file")
	}
	if strings.HasPrefix(path.Base(n), ".wh.") && (path.Base(n) != ".wh..wh..opq" || h.Size != 0 || !tree || strings.Count(n, "/") != 2) {
		return errors.New("unsupported whiteout")
	}
	return nil
}

func (s Store) extract(ctx context.Context, d string) (archive.Image, error) {
	m, cfg, err := s.metadata(d)
	if err != nil {
		return archive.Image{}, err
	}
	remaining := int64(maxExpanded)
	for i, desc := range m.Layers {
		if err = ctx.Err(); err != nil {
			return archive.Image{}, err
		}
		if err = checkLayer(localLayer{s, desc}, cfg.RootFS.DiffIDs[i], &remaining); err != nil {
			return archive.Image{}, err
		}
	}
	img, err := partial.CompressedToImage(localImage{s, d, m})
	if err != nil {
		return archive.Image{}, err
	}
	stream := mutate.Extract(img)
	defer stream.Close()
	files, err := archive.ReadMembers(stream)
	if err != nil {
		return archive.Image{}, err
	}
	if _, err = io.Copy(io.Discard, stream); err != nil {
		return archive.Image{}, err
	}
	for i := range files {
		files[i].Name = strings.TrimPrefix(files[i].Name, "tariboy/")
	}
	return verifyTree(files, cfg)
}

func (s Store) materialize(ctx context.Context, d string) error {
	unlock, err := flock.LockContext(ctx, filepath.Join(s.Dir+".locks", "snapshot-"+d))
	if err != nil {
		return err
	}
	defer unlock()
	target := s.SnapshotDir(d)
	if _, err = os.Lstat(target); err == nil {
		if _, err = s.snapshot(d); err == nil {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	img, err := s.extract(ctx, d)
	if err != nil {
		return err
	}
	parent := filepath.Dir(target)
	if err = os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = writeTree(stage, img.Members); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// Only replace an invalid snapshot. Never remove a healthy tree in use.
	if _, err = os.Lstat(target); err == nil {
		if err = os.Rename(target, stage+".invalid"); err != nil {
			return err
		}
		if err = os.Rename(stage, target); err != nil {
			return errors.Join(err, os.Rename(stage+".invalid", target))
		}
		return os.RemoveAll(stage + ".invalid")
	}
	return os.Rename(stage, target)
}

func writeTree(dir string, files []archive.Member) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, m := range files {
		if err = root.MkdirAll(filepath.Dir(m.Name), 0700); err != nil {
			return err
		}
		f, err := root.OpenFile(m.Name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, os.FileMode(m.Mode)&0500)
		if err != nil {
			return err
		}
		_, err = f.Write(m.Body)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
