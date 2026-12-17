// Package lock reads and writes tbox-lock.json, which pins every remote
// skill and prompt entry of an image source to a commit or a content hash.
package lock

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
)

// Filename is the lock file next to a Tariboyfile.
const Filename = "tbox-lock.json"

const currentVersion = 1

// Entry pins one remote entry. Kind is "git" or "url". Commit is set for git.
// SHA256 is the tree_sha256 of a skill directory or the body hash of a file.
type Entry struct {
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	Path   string `json:"path,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Commit string `json:"commit,omitempty"`
	SHA256 string `json:"sha256"`
}

// File is the content of a lock file.
type File struct {
	Version int              `json:"version"`
	Entries map[string]Entry `json:"entries"`
}

// Key identifies a remote entry by its declared address.
func Key(kind, url, path, ref string) string {
	return kind + "|" + url + "|" + path + "|" + ref
}

// maxLockBytes bounds a lock file, like skills-lock.json.
const maxLockBytes = 4 << 20

// Read loads the lock at path. A missing file is an empty lock. The file is
// not followed through a symlink and may hold at most 4 MiB.
func Read(path string) (File, error) {
	data, err := fsafe.ReadFileNoFollow(path, maxLockBytes)
	if errors.Is(err, os.ErrNotExist) {
		return File{Version: currentVersion, Entries: map[string]Entry{}}, nil
	}
	if err != nil {
		return File{}, err
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if f.Version != currentVersion {
		return File{}, fmt.Errorf("%s: unsupported lock version %d", path, f.Version)
	}
	if f.Entries == nil {
		f.Entries = map[string]Entry{}
	}
	return f, nil
}

// Pin returns the recorded revision, if any.
func (f File) Pin(key string) *Entry {
	if e, ok := f.Entries[key]; ok {
		return &e
	}
	return nil
}

// Write stores the lock at path atomically with sorted keys and a trailing
// newline.
func (f File) Write(path string) error {
	f.Version = currentVersion
	if f.Entries == nil {
		f.Entries = map[string]Entry{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lock-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// PathFor returns where the lock of an image source lives: next to the
// Tariboyfile when sourceDir is writable and not inside the Stores
// directory, otherwise under <home>/locks keyed by the absolute source path.
func PathFor(sourceDir string, home paths.Home) string {
	abs, err := filepath.Abs(sourceDir)
	if err != nil {
		abs = sourceDir
	}
	if !underStores(abs, home) && writable(abs) {
		return filepath.Join(abs, Filename)
	}
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(string(home), "locks", hex.EncodeToString(sum[:])+".json")
}

func canonical(p string) string {
	if c, err := filepath.EvalSymlinks(p); err == nil {
		return c
	}
	return filepath.Clean(p)
}

func underStores(abs string, home paths.Home) bool {
	abs = canonical(abs)
	for _, dir := range []string{home.StoresDir(), home.StoreWorkdir().StoresDir()} {
		rel, err := filepath.Rel(canonical(dir), abs)
		if err == nil && filepath.IsLocal(rel) {
			return true
		}
	}
	return false
}

// writable reports whether the process may create files in dir. It asks the
// kernel without writing anything.
func writable(dir string) bool {
	return syscall.Access(dir, 2) == nil // W_OK
}
