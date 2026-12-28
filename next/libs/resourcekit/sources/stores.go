// Package stores keeps the registry of Stores: git repositories, https
// archives and local directories that hold images, skills and prompts. A
// Store is untrusted content; this package never executes anything from it.
package stores

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/fetch"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/gitx"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/google/uuid"
)

// Kind is the source kind of a Store.
type Kind string

// The Store kinds.
const (
	KindRegistry Kind = "registry"
	KindGit      Kind = "git"
	KindURL      Kind = "url"
	KindDir      Kind = "dir"
)

const (
	registryVersion = 1
	maxRegistry     = 1 << 20
)

var (
	// ErrNotFound marks a Store name that is not registered.
	ErrNotFound = errors.New("store not found")

	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// Store is one registered Store.
type Store struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name"`
	Kind     Kind   `json:"kind"`
	Source   string `json:"source"`
	Ref      string `json:"ref,omitempty"`
	Commit   string `json:"commit,omitempty"`
	Writable bool   `json:"writable,omitempty"`
	Upstream string `json:"upstream,omitempty"`
}

// Registry is the registry of a standalone home. HTTP and Git are the production
// clients when left zero.
type Registry struct {
	Home paths.Home
	Git  gitx.Git
	HTTP fetch.Client
	// Cwd resolves relative directory sources in Add.
	Cwd string
}

type registryFile struct {
	Version int     `json:"version"`
	Stores  []Store `json:"stores"`
}

func (r Registry) file() string     { return filepath.Join(string(r.Home), "sources.json") }
func (r Registry) lockFile() string { return filepath.Join(string(r.Home), "sources.lock") }

// Root is empty for an OCI reference, which has no checkout.
func (r Registry) Root(s Store) string {
	if s.Kind == KindRegistry {
		return ""
	}
	if s.Kind == KindDir {
		return s.Source
	}
	return filepath.Join(r.Checkouts(), s.Name)
}

// ValidName reports whether name is a legal Store name.
func ValidName(name string) bool { return namePattern.MatchString(name) }

func (r Registry) load() ([]Store, error) {
	body, err := fsafe.ReadFileNoFollow(r.file(), maxRegistry)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read store registry: %w", err)
	}
	var f registryFile
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, fmt.Errorf("parse store registry: %w", err)
	}
	if f.Version != registryVersion {
		return nil, fmt.Errorf("store registry has unsupported version %d", f.Version)
	}
	if f.Stores == nil {
		return []Store{}, nil
	}
	return f.Stores, nil
}

// Save publishes a complete registry. The caller must hold Lock.
func (r Registry) Save(list []Store) error {
	body, err := json.MarshalIndent(registryFile{Version: registryVersion, Stores: list}, "", "  ")
	if err != nil {
		return err
	}
	if len(body)+1 > maxRegistry {
		return errors.New("store registry too large")
	}
	if err := os.MkdirAll(string(r.Home), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(string(r.Home), ".stores-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(body, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), r.file())
}

// List returns the registered Stores in registration order.
func (r Registry) List() ([]Store, error) { return r.load() }

// Get returns the Store called name.
func (r Registry) Get(name string) (Store, error) {
	list, err := r.load()
	if err != nil {
		return Store{}, err
	}
	for _, s := range list {
		if s.Name == name {
			return s, nil
		}
	}
	return Store{}, fmt.Errorf("%w: %s", ErrNotFound, name)
}

// Lock protects registration updates and managed trees across processes.
func (r Registry) Lock(ctx context.Context) (func(), error) {
	return flock.LockContext(ctx, r.lockFile())
}

// update runs fn on the registry under the registry lock and saves the list
// when fn returns nil.
func (r Registry) update(fn func(list []Store) ([]Store, error)) error {
	unlock, err := flock.Lock(r.lockFile())
	if err != nil {
		return err
	}
	defer unlock()
	list, err := r.load()
	if err != nil {
		return err
	}
	list, err = fn(list)
	if err != nil {
		return err
	}
	return r.Save(list)
}

func find(list []Store, name string) int {
	for i, s := range list {
		if s.Name == name {
			return i
		}
	}
	return -1
}

// IsArchiveURL reports whether a source is a supported HTTPS archive.
func IsArchiveURL(s string) bool {
	if !strings.HasPrefix(s, "https://") {
		return false
	}
	p := strings.ToLower(s)
	return strings.HasSuffix(p, ".tar.gz") || strings.HasSuffix(p, ".tgz") || strings.HasSuffix(p, ".zip")
}

const sourceForms = "not a known form: want a git repository (https://, ssh://, user@host:path or owner/repo), " +
	"an https:// archive URL ending in .tar.gz, .tgz or .zip, or an existing directory"

// checkRemoteSource gives the specific error for a source that is meant as
// a URL but cannot be one: http:// (https is required), or an archive URL
// with a query or fragment.
func checkRemoteSource(source string, allowLocal bool) error {
	lower := strings.ToLower(source)
	if strings.HasPrefix(lower, "http://") && !allowLocal {
		return fmt.Errorf("store URL %s uses http://; https is required", gitx.DisplayAddress(source))
	}
	i := strings.IndexAny(source, "?#")
	if strings.HasPrefix(lower, "https://") && i >= 0 && IsArchiveURL(source[:i]) {
		return fmt.Errorf("archive URL must not carry a query or fragment: %s", gitx.DisplayAddress(source))
	}
	return nil
}

// Add registers a Store after it has been cloned, downloaded or checked.
func (r Registry) Add(ctx context.Context, name, source, ref string) (Store, error) {
	if !ValidName(name) {
		return Store{}, fmt.Errorf("invalid store name %q: want lower-case letters, digits, '.', '_' and '-'", name)
	}
	var out Store
	err := r.update(func(list []Store) ([]Store, error) {
		if find(list, name) >= 0 {
			return nil, fmt.Errorf("store %s already exists", name)
		}
		s, err := r.Materialize(ctx, name, strings.TrimSpace(source), ref)
		if err != nil {
			return nil, err
		}
		s.ID = "store_" + uuid.NewString()
		out = s
		return append(list, s), nil
	})
	return out, err
}

// Materialize prepares a new Store under Lock before its registration is saved.
func (r Registry) Materialize(ctx context.Context, name, source, ref string) (Store, error) {
	if !ValidName(name) {
		return Store{}, errors.New("invalid store name")
	}
	if pathLike(source) {
		dir, ok := r.localDir(source)
		if !ok {
			return Store{}, fmt.Errorf("directory not found: %s", source)
		}
		if ref != "" {
			return Store{}, errors.New("--ref applies to git stores only")
		}
		return Store{Name: name, Kind: KindDir, Source: dir}, nil
	}
	if dir, ok := r.localDir(source); ok {
		if ref != "" {
			return Store{}, errors.New("--ref applies to git stores only")
		}
		return Store{Name: name, Kind: KindDir, Source: dir}, nil
	}
	if err := checkRemoteSource(source, r.Git.AllowLocal); err != nil {
		return Store{}, err
	}
	if err := r.checkParent(); err != nil {
		return Store{}, err
	}
	dest := filepath.Join(r.Checkouts(), name)
	if _, err := os.Lstat(dest); err == nil {
		return Store{}, fmt.Errorf("managed Store path exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Store{}, err
	}
	if IsArchiveURL(source) {
		if ref != "" {
			return Store{}, errors.New("--ref applies to git stores only")
		}
		if err := r.download(ctx, source, dest); err != nil {
			return Store{}, err
		}
		return Store{Name: name, Kind: KindURL, Source: source}, nil
	}
	url, err := gitx.NormalizeURL(source, r.Git.AllowLocal)
	if err != nil && !strings.Contains(source, "://") {
		return Store{}, fmt.Errorf("store source %q is %s", gitx.DisplayAddress(source), sourceForms)
	}
	if err != nil {
		return Store{}, err
	}
	commit, err := r.Git.Clone(ctx, url, ref, dest)
	if err != nil {
		return Store{}, err
	}
	return Store{Name: name, Kind: KindGit, Source: url, Ref: ref, Commit: commit}, nil
}

// pathLike reports whether source is written as a filesystem path; such a
// source is never read as owner/repo.
func pathLike(source string) bool {
	return strings.HasPrefix(source, "/") || strings.HasPrefix(source, "./") ||
		strings.HasPrefix(source, "../") || strings.HasPrefix(source, "~")
}

// localDir returns the absolute directory source names, if it names one.
func (r Registry) localDir(source string) (string, bool) {
	if source == "" || strings.Contains(source, "://") {
		return "", false
	}
	p := source
	if !filepath.IsAbs(p) {
		if r.Cwd == "" {
			return "", false
		}
		p = filepath.Join(r.Cwd, p)
	}
	// The canonical path is stored, so paths built from Root never pass
	// through a symlink, which the build rejects.
	p, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", false
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return "", false
	}
	return p, true
}

func (r Registry) download(ctx context.Context, url, dest string) error {
	data, err := r.HTTP.Get(ctx, url, fetch.DefaultLimits.MaxCompressed)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := fetch.ExtractStoreArchive(data, dest); err != nil {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("extract %s: %w", gitx.DisplayAddress(url), err)
	}
	return nil
}

func (r Registry) checkParent() error {
	fi, err := os.Lstat(r.Checkouts())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return errors.New("managed Stores parent is not a real directory")
	}
	return nil
}

// removeOwn deletes path only when it is a direct child of the stores
// directory. A symlink is removed itself, never followed.
func (r Registry) removeOwn(path string) error {
	path = filepath.Clean(path)
	if filepath.Dir(path) != filepath.Clean(r.Checkouts()) || strings.HasPrefix(filepath.Base(path), "..") {
		return fmt.Errorf("refusing to remove %s outside %s", path, r.Checkouts())
	}
	if err := r.checkParent(); err != nil {
		return err
	}
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return os.Remove(path)
	}
	return os.RemoveAll(path)
}

// Refresh updates the content of a Store: a git Store pulls its ref, a url
// Store downloads again and swaps the tree, a dir Store changes nothing.
func (r Registry) Refresh(ctx context.Context, name string) (Store, error) {
	return r.change(ctx, name, r.refresh)
}

// RefreshLocked uses the caller's locked registration snapshot.
func (r Registry) RefreshLocked(ctx context.Context, list []Store, name string) (Store, error) {
	return r.changeLocked(ctx, list, name, r.refresh)
}

func (r Registry) cleanCheckout(ctx context.Context, s Store) error {
	if s.Upstream != "" && s.Upstream != s.Commit {
		return errors.New("unpublished Git commits")
	}
	return r.Git.CheckCheckout(ctx, r.Root(s), s.Source, s.Commit, true)
}

func (r Registry) refresh(ctx context.Context, s Store) (Store, error) {
	switch s.Kind {
	case KindGit:
		if err := r.cleanCheckout(ctx, s); err != nil {
			return s, err
		}
		commit, err := r.Git.Pull(ctx, r.Root(s), s.Ref)
		if err != nil {
			return s, err
		}
		s.Commit = commit
		if s.Upstream != "" {
			s.Upstream = commit
			s.Writable = r.Git.PublishBranch(ctx, r.Root(s), s.Source, s.Ref, commit, commit, true) == nil
		}
	case KindURL:
		if err := r.RefreshArchive(ctx, s); err != nil {
			return s, err
		}
	}
	return s, nil
}

// RefreshArchive downloads the archive of s into a new directory and replaces
// the old tree with it. The old tree stays in place when anything fails.
func (r Registry) RefreshArchive(ctx context.Context, s Store) error {
	if !ValidName(s.Name) || s.Kind != KindURL || !IsArchiveURL(s.Source) {
		return errors.New("invalid archive Store")
	}
	if err := r.checkParent(); err != nil {
		return err
	}
	root := r.Root(s)
	fresh := filepath.Join(r.Checkouts(), "."+s.Name+".new")
	old := filepath.Join(r.Checkouts(), "."+s.Name+".old")
	_ = r.removeOwn(fresh)
	_ = r.removeOwn(old)
	if err := r.download(ctx, s.Source, fresh); err != nil {
		return err
	}
	if err := os.Rename(root, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = r.removeOwn(fresh)
		return err
	}
	if err := os.Rename(fresh, root); err != nil {
		_ = os.Rename(old, root)
		_ = r.removeOwn(fresh)
		return err
	}
	_ = r.removeOwn(old)
	return nil
}

// SetRef moves a git Store to ref; "" returns it to the default branch. The
// registration is unchanged when the checkout fails.
func (r Registry) SetRef(ctx context.Context, name, ref string) (Store, error) {
	return r.change(ctx, name, func(ctx context.Context, s Store) (Store, error) {
		if s.Kind != KindGit {
			return s, errors.New("ref applies to git stores only")
		}
		if err := r.cleanCheckout(ctx, s); err != nil {
			return s, err
		}
		commit, err := r.Git.Pull(ctx, r.Root(s), ref)
		if err != nil {
			return s, err
		}
		s.Ref, s.Commit = ref, commit
		s.Writable, s.Upstream = false, ""
		return s, nil
	})
}

// change applies fn to one Store under the registry lock.
func (r Registry) change(ctx context.Context, name string, fn func(context.Context, Store) (Store, error)) (Store, error) {
	unlock, err := r.Lock(ctx)
	if err != nil {
		return Store{}, err
	}
	defer unlock()
	list, err := r.load()
	if err != nil {
		return Store{}, err
	}
	return r.changeLocked(ctx, list, name, fn)
}

func (r Registry) changeLocked(ctx context.Context, list []Store, name string, fn func(context.Context, Store) (Store, error)) (Store, error) {
	i := find(list, name)
	if i < 0 {
		return Store{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	prior := list[i]
	next, err := fn(ctx, prior)
	if err != nil {
		return Store{}, err
	}
	list[i] = next
	if err = r.Save(list); err != nil {
		list[i] = prior
		if prior.Kind == KindGit && prior.Commit != next.Commit {
			rollback := r.Git.RestoreCheckout(context.WithoutCancel(ctx), r.Root(prior), prior.Source, next.Commit, prior.Commit)
			return Store{}, errors.Join(err, rollback)
		}
		return Store{}, err
	}
	return next, nil
}

// Remove unregisters a Store and deletes the managed clone or extracted
// archive. A dir Store's directory and built images are never touched.
func (r Registry) Remove(name string) error {
	unlock, err := r.Lock(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	list, err := r.load()
	if err != nil {
		return err
	}
	return r.RemoveLocked(context.Background(), list, name)
}

// RemoveLocked unregisters and cleans up a Store under Lock.
func (r Registry) RemoveLocked(ctx context.Context, list []Store, name string) error {
	var own string
	i := find(list, name)
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if s := list[i]; s.Kind == KindGit || s.Kind == KindURL {
		if !ValidName(s.Name) {
			return fmt.Errorf("refusing to remove store with invalid name %q", s.Name)
		}
		own = r.Root(s)
		if s.Kind == KindGit {
			if fi, err := os.Lstat(own); err == nil && fi.IsDir() {
				if err := r.cleanCheckout(ctx, s); err != nil {
					return err
				}
				if err := r.Git.CheckLocalHistory(ctx, own, s.Commit); err != nil {
					return err
				}
			} else if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	err := r.Save(append(list[:i:i], list[i+1:]...))
	if err != nil || own == "" {
		return err
	}
	// The registration is saved first: a failed save leaves nothing dangling.
	return r.removeOwn(own)
}

// Selector names one item of one Store as STORE/NAME.
type Selector struct{ Store, Name string }

// ParseSelector splits STORE/NAME; it is true only for exactly one '/' with
// both sides non-empty.
func ParseSelector(s string) (Selector, bool) {
	store, name, ok := strings.Cut(s, "/")
	if !ok || store == "" || name == "" || strings.Contains(name, "/") {
		return Selector{}, false
	}
	return Selector{Store: store, Name: name}, true
}

func (r Registry) Checkouts() string { return filepath.Join(string(r.Home), "checkouts") }
