package module

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"golang.org/x/sys/unix"
)

func directory(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return checkDir(path)
}

func checkDir(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("expected directory at %s", path)
	}
	return nil
}

func regular(path string, executable bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && (!fi.Mode().IsRegular() || executable && fi.Mode()&0111 == 0) {
		err = fmt.Errorf("invalid module file %s", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func (h *Host) Preview(ctx context.Context, path string) (moduleproto.Manifest, error) {
	var zero moduleproto.Manifest
	list, err := h.List(ctx)
	if err != nil {
		return zero, err
	}
	var catalog moduleproto.Permissions
	if h.hooks.Catalog != nil {
		catalog = h.hooks.Catalog()
	}
	catalog.Methods = slices.Clip(catalog.Methods)
	catalog.Subscriptions = slices.Clip(catalog.Subscriptions)
	for _, item := range list {
		m := item.Manifest
		for _, s := range m.Services {
			for _, method := range s.Methods {
				catalog.Methods = append(catalog.Methods, m.Name+"."+s.Name+"."+method)
			}
		}
		for _, event := range m.Events {
			catalog.Subscriptions = append(catalog.Subscriptions, m.Name+"."+event)
		}
	}
	m, err := readManifest(filepath.Clean(path), catalog)
	if err != nil {
		return zero, err
	}
	for _, item := range list {
		if item.Manifest.Name == m.Name {
			return zero, errors.New("module already installed")
		}
	}
	return m, nil
}

func readManifest(path string, catalog moduleproto.Permissions) (moduleproto.Manifest, error) {
	var zero moduleproto.Manifest
	info, err := os.Lstat(path)
	if err != nil {
		return zero, err
	}
	if !info.IsDir() {
		return zero, errors.New("expected module package directory")
	}
	dir, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer dir.Close()
	files, err := dir.Readdirnames(3)
	if err != nil || len(files) != 2 || !slices.Contains(files, "module.json") {
		return zero, errors.New("expected only module.json and one binary")
	}
	f, err := regular(filepath.Join(path, "module.json"), false)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	m, err := moduleproto.Decode(f, catalog)
	if err != nil {
		return zero, err
	}
	switch m.Name {
	case "version", "operation", "update", "rollback", "help", "completion", "config", "paths", "doctor", "agent", "iteration", "image", "mail", "module", "thread", "harness", "transcript", "tui":
		return zero, errors.New("module conflicts with CLI command")
	}
	if !slices.Contains(files, m.Binary) {
		return zero, errors.New("missing declared module binary")
	}
	bin, err := regular(filepath.Join(path, m.Binary), true)
	if err != nil {
		return zero, err
	}
	return m, bin.Close()
}

func packageDigest(manifest, binaryHash []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(append(manifest, binaryHash...)))
}

func (h *Host) PreviewDigest(ctx context.Context, path string) (moduleproto.Manifest, string, error) {
	m, err := h.Preview(ctx, path)
	if err != nil {
		return m, "", err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return m, "", err
	}
	f, err := regular(filepath.Join(path, m.Binary), true)
	if err != nil {
		return m, "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return m, "", err
	}
	return m, packageDigest(raw, hash.Sum(nil)), nil
}

func changedPackage() error {
	return diagnostickit.New("module.package_changed", "Module package changed").WithHint("Preview the package again and approve the new installation.")
}

func (h *Host) PrepareInstall(ctx context.Context, path string, approved moduleproto.Permissions, digest string) (func(context.Context) (Info, error), error) {
	m, actual, err := h.PreviewDigest(ctx, path)
	if err != nil {
		return nil, err
	}
	if digest != actual {
		return nil, changedPackage()
	}
	if !samePermissions(m.Permissions, approved) {
		return nil, errors.New("module permissions require exact approval")
	}
	return func(ctx context.Context) (Info, error) { return h.install(ctx, path, m.Permissions, digest) }, nil
}

func samePermissions(a, b moduleproto.Permissions) bool {
	return slices.Equal(a.Methods, b.Methods) && slices.Equal(a.Subscriptions, b.Subscriptions)
}

func (h *Host) Install(ctx context.Context, path string, approved moduleproto.Permissions) (Info, error) {
	return h.install(ctx, path, approved, "")
}

func (h *Host) install(ctx context.Context, path string, approved moduleproto.Permissions, expected string) (Info, error) {
	m, err := h.Preview(ctx, path)
	if err != nil {
		return Info{}, err
	}
	if !samePermissions(m.Permissions, approved) {
		return Info{}, errors.New("module permissions require exact approval")
	}
	if err = h.reserve(m.Name); err != nil {
		return Info{}, err
	}
	defer h.release(m.Name)

	// Preview's snapshot predates the name reservation.
	if _, err := h.Inspect(ctx, m.Name); err == nil {
		return Info{}, errors.New("module already installed")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Info{}, err
	}
	if err = checkDir(h.root); err != nil {
		return Info{}, err
	}
	if _, err = os.Lstat(filepath.Join(h.root, ".removing-"+m.Name)); err == nil {
		return Info{}, errors.New("module cleanup pending: retry uninstall")
	} else if !errors.Is(err, os.ErrNotExist) {
		return Info{}, err
	}
	dir := filepath.Join(h.root, m.Name)
	if err = directory(dir); err != nil {
		return Info{}, err
	}
	dest := filepath.Join(dir, "package")
	if err = preparePackage(dest, m.Binary); err != nil {
		return Info{}, err
	}
	raw, err := json.Marshal(m)
	if err == nil {
		var digest []byte
		digest, err = copyBinary(filepath.Join(path, m.Binary), filepath.Join(dest, m.Binary))
		if err == nil && expected != "" && packageDigest(raw, digest) != expected {
			err = changedPackage()
		}
		if err == nil {
			err = h.change(ctx, m.Name, "installed", "INSERT INTO modules(name,manifest,digest) VALUES(?,?,?)", m.Name, raw, digest)
		}
	}
	if err != nil {
		return Info{}, errors.Join(err, os.RemoveAll(dest))
	}
	h.mu.Lock()
	h.installations[m.Name] = new(byte)
	h.mu.Unlock()
	return Info{Manifest: m}, nil
}

// Only an empty directory or a single copied executable can precede the INSERT.
func preparePackage(dir, binary string) error {
	if err := directory(dir); err != nil {
		return err
	}
	found, err := packageContents(os.DirFS(dir), ".", binary)
	if err != nil || !found {
		return err
	}
	return os.Remove(filepath.Join(dir, binary))
}

func packageContents(root fs.FS, dir, binary string) (bool, error) {
	entries, err := fs.ReadDir(root, dir)
	if err != nil || len(entries) == 0 {
		return false, err
	}
	if len(entries) != 1 || entries[0].Name() != binary || !entries[0].Type().IsRegular() {
		return false, errors.New("unexpected installed package contents")
	}
	return true, nil
}

func copyBinary(src, dest string) ([]byte, error) {
	f, err := regular(src, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, hash), f)
	return hash.Sum(nil), errors.Join(err, out.Sync(), out.Close())
}

func (h *Host) verify(ctx context.Context, m moduleproto.Manifest) (string, error) {
	var digest []byte
	if err := h.store.DB.QueryRowContext(ctx, "SELECT digest FROM modules WHERE name=?", m.Name).Scan(&digest); err != nil {
		return "", err
	}
	if !moduleproto.ValidName(m.Name) || filepath.Base(m.Binary) != m.Binary {
		return "", errors.New("invalid installed module")
	}
	dir := filepath.Join(h.root, m.Name, "package")
	for _, path := range []string{h.root, filepath.Dir(dir), dir} {
		if err := checkDir(path); err != nil {
			return "", err
		}
	}
	if _, err := packageContents(os.DirFS(dir), ".", m.Binary); err != nil {
		return "", err
	}
	bin := filepath.Join(dir, m.Binary)
	f, err := regular(bin, true)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", err
	}
	if !bytes.Equal(hash.Sum(nil), digest) {
		return "", errors.New("installed executable has changed")
	}
	return bin, nil
}
