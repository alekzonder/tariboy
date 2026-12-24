package moduleproto

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func rootFile(root *os.Root, path string, executable bool) (*os.File, error) {
	before, err := root.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("invalid module file %s", path)
	}
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && (!os.SameFile(before, fi) || executable && fi.Mode()&0111 == 0) {
		err = fmt.Errorf("invalid module file %s", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Executables returns the server followed by clients in manifest order.
func (m Manifest) Executables() []string {
	if m.Binary == "" {
		return nil
	}
	names := []string{m.Binary}
	for _, p := range m.Programs {
		names = append(names, p.Name)
	}
	return names
}

// OpenPackageRoot pins a package directory, rejecting links and replacements.
func OpenPackageRoot(path string) (*os.Root, error) {
	return openDir(nil, filepath.Clean(path))
}

func openDir(parent *os.Root, path string) (*os.Root, error) {
	stat, open := os.Lstat, os.OpenRoot
	if parent != nil {
		stat, open = parent.Lstat, parent.OpenRoot
	}
	before, err := stat(path)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, errors.New("expected module package directory")
	}
	root, err := open(path)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(before, info) {
		root.Close()
		return nil, errors.New("module package directory changed")
	}
	return root, nil
}

// ReadPackage validates the declared files. Offline clients pass nil because
// only the host has a live permission catalog.
func ReadPackage(path string, catalog *Permissions) (Manifest, error) {
	var zero Manifest
	root, err := OpenPackageRoot(path)
	if err != nil {
		return zero, err
	}
	defer root.Close()
	f, err := rootFile(root, "module.json", false)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	m, err := decode(f, catalog)
	if err != nil {
		return zero, err
	}
	dir, err := root.Open(".")
	if err != nil {
		return zero, err
	}
	defer dir.Close()
	declared := map[string]bool{"module.json": true}
	for _, name := range m.Executables() {
		declared[name] = true
	}
	if len(m.Assets) > 0 {
		declared["assets"] = true
	}
	files, err := dir.Readdirnames(len(declared) + 1)
	if err != nil || len(files) != len(declared) {
		return zero, errors.New("expected only module.json and declared package entries")
	}
	for _, name := range files {
		if !declared[name] {
			return zero, fmt.Errorf("unexpected module file %q", name)
		}
		if name == "module.json" {
			continue
		}
		if name == "assets" && len(m.Assets) > 0 {
			if err := m.CheckAssets(root, false); err != nil {
				return zero, err
			}
			continue
		}
		bin, err := rootFile(root, name, true)
		if err != nil {
			return zero, err
		}
		if err := bin.Close(); err != nil {
			return zero, err
		}
	}
	return m, nil
}

// CopyExecutable opens a regular executable without following symlinks and
// returns the SHA-256 of exactly the bytes written.
func CopyExecutable(src string, dst io.Writer) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(src))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := rootFile(root, filepath.Base(src), true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, hash), f)
	return hash.Sum(nil), err
}
