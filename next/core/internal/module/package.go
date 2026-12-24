package module

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/alekzonder/tariboy/next/core/internal/storage"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/doug-martin/goqu/v9"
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
	m, err := moduleproto.ReadPackage(path, &catalog)
	if err != nil {
		return zero, err
	}
	switch m.Name {
	case "version", "operation", "update", "rollback", "help", "completion", "config", "paths", "doctor", "agent", "iteration", "image", "mail", "module", "thread", "harness", "transcript", "tui":
		return zero, errors.New("module conflicts with CLI command")
	}
	return m, checkConflicts(list, m)
}

func checkConflicts(list []Info, m moduleproto.Manifest) error {
	names := map[string]bool{}
	for _, p := range m.Programs {
		names[p.Name] = true
	}
	for _, item := range list {
		if item.Manifest.Name == m.Name {
			return errors.New("module already installed")
		}
		for _, p := range item.Manifest.Programs {
			if names[p.Name] {
				return fmt.Errorf("program %q already supplied by %s", p.Name, item.Manifest.Name)
			}
		}
	}
	return nil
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
	digest, _, err := packageFiles(path, "", m)
	if err != nil {
		return m, "", err
	}
	return m, packageDigest(raw, digest), nil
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
	return func(ctx context.Context) (Info, error) {
		current, err := h.Preview(ctx, path)
		if err != nil {
			return Info{}, err
		}
		// Cleanup must use only the manifest approved at submission.
		if !reflect.DeepEqual(current, m) {
			return Info{}, changedPackage()
		}
		return h.install(ctx, path, current, digest)
	}, nil
}

func samePermissions(a, b moduleproto.Permissions) bool {
	return slices.Equal(a.Methods, b.Methods) && slices.Equal(a.Subscriptions, b.Subscriptions)
}

func (h *Host) Install(ctx context.Context, path string, approved moduleproto.Permissions) (Info, error) {
	m, err := h.Preview(ctx, path)
	if err != nil {
		return Info{}, err
	}
	if !samePermissions(m.Permissions, approved) {
		return Info{}, errors.New("module permissions require exact approval")
	}
	return h.install(ctx, path, m, "")
}

func (h *Host) install(ctx context.Context, path string, m moduleproto.Manifest, expected string) (Info, error) {
	if err := h.reserve(m.Name, m.Programs...); err != nil {
		return Info{}, err
	}
	defer h.release(m.Name, m.Programs...)

	// Preview's snapshot predates the name reservation.
	list, err := h.List(ctx)
	if err != nil {
		return Info{}, err
	}
	if err = checkConflicts(list, m); err != nil {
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
	if err = preparePackage(dest, m); err != nil {
		return Info{}, err
	}
	raw, err := json.Marshal(m)
	if err == nil {
		var digest []byte
		digest, _, err = packageFiles(path, dest, m)
		if err == nil && expected != "" && packageDigest(raw, digest) != expected {
			err = changedPackage()
		}
		if err == nil {
			err = h.change(ctx, m.Name, "installed", sqlite.Insert("modules").Prepared(true).
				Rows(goqu.Record{"name": m.Name, "manifest": raw, "digest": digest}))
		}
	}
	if err != nil {
		return Info{}, errors.Join(err, preparePackage(dest, m))
	}
	h.mu.Lock()
	h.installations[m.Name] = new(byte)
	h.mu.Unlock()
	return Info{Manifest: m}, nil
}

// A crash can leave any prefix of the package copies. Inspect everything
// before removing even one file, and never touch the adjacent data directory.
func preparePackage(dir string, m moduleproto.Manifest) error {
	if err := directory(dir); err != nil {
		return err
	}
	root, err := moduleproto.OpenPackageRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := packageContents(root, m)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		remove := root.Remove
		if entry.IsDir() {
			remove = root.RemoveAll
		}
		if err := remove(entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

func packageContents(root *os.Root, m moduleproto.Manifest) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	names := m.Executables()
	for _, e := range entries {
		if e.Name() == "assets" && e.IsDir() && len(m.Assets) > 0 {
			if err := m.CheckAssets(root, true); err != nil {
				return nil, err
			}
			continue
		}
		if !e.Type().IsRegular() || !slices.Contains(names, e.Name()) {
			return nil, errors.New("unexpected installed package contents")
		}
	}
	return entries, nil
}

// Preserve the server-only digest. Bind each additional hash to its filename.
func executables(src, dest string, m moduleproto.Manifest) ([]byte, error) {
	var digest []byte
	for i, name := range m.Executables() {
		path := filepath.Join(src, name)
		var hash []byte
		var err error
		if dest == "" {
			hash, err = moduleproto.CopyExecutable(path, io.Discard)
		} else {
			hash, err = copyBinary(path, filepath.Join(dest, name))
		}
		if err != nil {
			return nil, err
		}
		if i > 0 {
			hash = programHash(name, hash)
		}
		digest = append(digest, hash...)
	}
	return digest, nil
}

func programHash(name string, hash []byte) []byte {
	sum := sha256.Sum256(append([]byte(name), hash...))
	return sum[:]
}

func copyBinary(src, dest string) ([]byte, error) {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return nil, err
	}
	hash, err := moduleproto.CopyExecutable(src, out)
	err = errors.Join(err, out.Sync(), out.Close())
	if err != nil {
		err = errors.Join(err, os.Remove(dest))
	}
	return hash, err
}

func (h *Host) digest(ctx context.Context, name string) ([]byte, error) {
	var digest []byte
	query := goqu.From("modules").Select("digest").Where(goqu.Ex{"name": name})
	err := storage.Scan(ctx, h.store.DB, query, &digest)
	return digest, err
}

func (h *Host) verify(ctx context.Context, m moduleproto.Manifest) (string, error) {
	_, err := h.verifyPackage(ctx, m)
	if err != nil {
		return "", err
	}
	return filepath.Join(h.root, m.Name, "package", m.Binary), nil
}

func (h *Host) verifyPackage(ctx context.Context, m moduleproto.Manifest) (map[string]moduleproto.Asset, error) {
	digest, err := h.digest(ctx, m.Name)
	if err != nil {
		return nil, err
	}
	if err := m.Validate(m.Permissions); err != nil {
		return nil, errors.New("invalid installed module")
	}
	dir := filepath.Join(h.root, m.Name, "package")
	for _, path := range []string{h.root, filepath.Dir(dir)} {
		if err := checkDir(path); err != nil {
			return nil, err
		}
	}
	root, err := moduleproto.OpenPackageRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err := packageContents(root, m); err != nil {
		return nil, err
	}
	hash, assets, err := packageFiles(dir, "", m)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(hash, digest) {
		return nil, errors.New("installed package has changed")
	}
	return assets, nil
}

// CopyProgram checks the bytes actually delivered to an iteration, even if the
// provider's installed package has changed since its launch.
func (h *Host) CopyProgram(ctx context.Context, s *Session, index int, bin string) error {
	m := s.Manifest
	if h.Ready(m.Name) != s {
		return errors.New("module unavailable")
	}
	digest, err := h.digest(ctx, m.Name)
	if err != nil {
		return err
	}
	name := m.Programs[index].Name
	dest := filepath.Join(bin, name)
	hash, err := copyBinary(filepath.Join(h.root, m.Name, "package", name), dest)
	if err != nil {
		return err
	}
	start := (index + 1) * sha256.Size
	if start+sha256.Size > len(digest) || !bytes.Equal(programHash(name, hash), digest[start:start+sha256.Size]) || h.Ready(m.Name) != s {
		return errors.Join(changedPackage(), os.Remove(dest))
	}
	return nil
}
