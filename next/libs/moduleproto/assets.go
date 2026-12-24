package moduleproto

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing/fstest"
)

// Asset identifies one approved tree on the private module channel.
type Asset struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dir     string `json:"dir"`
	Digest  string `json:"digest"`
}

func (m Manifest) validateAssets() error {
	for kind, dir := range m.Assets {
		if !identifier.MatchString(kind) || dir != "assets/"+kind {
			return fmt.Errorf("invalid asset directory %q", dir)
		}
	}
	if m.Binary == "" {
		if len(m.Assets) == 0 || m.CallerContext ||
			len(m.Programs)+len(m.Services)+len(m.Events)+len(m.Commands)+len(m.Tools) != 0 ||
			len(m.Permissions.Methods)+len(m.Permissions.Subscriptions) != 0 {
			return errors.New("module binary required")
		}
	} else if len(m.Assets) > 0 {
		if strings.EqualFold(m.Binary, "assets") {
			return errors.New("binary conflicts with assets")
		}
		for _, p := range m.Programs {
			if p.Name == "assets" {
				return errors.New("program conflicts with assets")
			}
		}
	}
	return nil
}

// CheckAssets allows missing declared trees only during recovery of a partial copy.
func (m Manifest) CheckAssets(root *os.Root, partial bool) error {
	info, err := root.Lstat("assets")
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("expected assets directory")
	}
	count := 0
	err = fs.WalkDir(root.FS(), "assets", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filepath.Dir(path) == "assets" {
			if !d.IsDir() || m.Assets[d.Name()] != path {
				return fmt.Errorf("unexpected asset %q", path)
			}
			count++
		} else if !validAsset(path, d) {
			return fmt.Errorf("invalid asset %q", path)
		}
		return nil
	})
	if err == nil && !partial && count != len(m.Assets) {
		return errors.New("missing declared assets")
	}
	return err
}

func validAsset(path string, d fs.DirEntry) bool {
	return fs.ValidPath(path) && !strings.Contains(path, "\\") && (d.IsDir() || d.Type().IsRegular())
}

// CopyAssets hashes a kind in stable directory order. A nil destination only verifies.
func CopyAssets(src, dst *os.Root, kind string) ([]byte, error) {
	return assetRecords(src, dst, kind, nil)
}

func assetRecords(src, dst *os.Root, kind string, snapshot fstest.MapFS) ([]byte, error) {
	if !identifier.MatchString(kind) {
		return nil, errors.New("invalid asset kind")
	}
	base := "assets/" + kind
	for _, path := range []string{"assets", base} {
		info, err := src.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("expected directory at %q", path)
		}
	}
	var records []byte
	err := fs.WalkDir(src.FS(), base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !validAsset(path, d) {
			return fmt.Errorf("invalid asset %q", path)
		}
		key := strings.TrimPrefix(path, base+"/")
		if d.IsDir() {
			if snapshot != nil && path != base {
				snapshot[key] = &fstest.MapFile{Mode: fs.ModeDir | 0700}
			}
			records = appendRecord(records, path+"/", nil)
			if dst != nil {
				return dst.Mkdir(path, 0700)
			}
			return nil
		}
		hash, err := copyAsset(src, dst, path, key, snapshot)
		if err != nil {
			return err
		}
		records = appendRecord(records, path, hash)
		return nil
	})
	return records, err
}

func appendRecord(records []byte, path string, hash []byte) []byte {
	records = binary.BigEndian.AppendUint64(records, uint64(len(path)))
	records = append(records, path...)
	return append(records, hash...)
}

func copyAsset(src, dst *os.Root, path, key string, snapshot fstest.MapFS) ([]byte, error) {
	in, err := rootFile(src, path, false)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	hash := sha256.New()
	var buf bytes.Buffer
	var out *os.File
	var w io.Writer = hash
	if dst != nil {
		out, err = dst.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		w = io.MultiWriter(out, hash)
	} else if snapshot != nil {
		w = io.MultiWriter(&buf, hash)
	}
	_, err = io.Copy(w, in)
	if out != nil {
		err = errors.Join(err, out.Sync(), out.Close())
	}
	if snapshot != nil {
		snapshot[key] = &fstest.MapFile{Data: buf.Bytes(), Mode: 0600}
	}
	return hash.Sum(nil), err
}

// ReadAssets returns only the bytes that matched the advertised digest.
func ReadAssets(a Asset) (fs.FS, error) {
	dir := filepath.Dir(a.Dir)
	if !filepath.IsAbs(a.Dir) || filepath.Clean(a.Dir) != a.Dir || filepath.Base(dir) != "assets" {
		return nil, errors.New("invalid asset directory")
	}
	root, err := OpenPackageRoot(filepath.Dir(dir))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snapshot := fstest.MapFS{}
	records, err := assetRecords(root, nil, filepath.Base(a.Dir), snapshot)
	if err != nil {
		return nil, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(records)) != a.Digest {
		return nil, errors.New("asset digest mismatch")
	}
	return snapshot, nil
}
