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

func regular(path string, executable bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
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

// Executables returns the server followed by clients in manifest order.
func (m Manifest) Executables() []string {
	names := []string{m.Binary}
	for _, p := range m.Programs {
		names = append(names, p.Name)
	}
	return names
}

// ReadPackage validates the declared files. Offline clients pass nil because
// only the host has a live permission catalog.
func ReadPackage(path string, catalog *Permissions) (Manifest, error) {
	var zero Manifest
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil {
		return zero, err
	}
	if !info.IsDir() {
		return zero, errors.New("expected module package directory")
	}
	f, err := regular(filepath.Join(path, "module.json"), false)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	m, err := decode(f, catalog)
	if err != nil {
		return zero, err
	}
	dir, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer dir.Close()
	files, err := dir.Readdirnames(len(m.Programs) + 3)
	if err != nil || len(files) != len(m.Programs)+2 {
		return zero, errors.New("expected only module.json and declared executables")
	}
	declared := map[string]bool{"module.json": true}
	for _, name := range m.Executables() {
		declared[name] = true
	}
	for _, name := range files {
		if !declared[name] {
			return zero, fmt.Errorf("unexpected module file %q", name)
		}
		if name == "module.json" {
			continue
		}
		bin, err := regular(filepath.Join(path, name), true)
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
	f, err := regular(src, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(dst, hash), f)
	return hash.Sum(nil), err
}
