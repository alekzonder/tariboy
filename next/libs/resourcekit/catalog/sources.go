package library

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/gitx"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
	"github.com/google/uuid"
)

type SourceInput struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Address  string `json:"address"`
	Branch   string `json:"branch,omitempty"`
	Writable bool   `json:"writable,omitempty"`
}
type SourceID struct {
	SourceID  string `json:"source_id"`
	Confirmed bool   `json:"confirmed,omitempty"`
}

func registered(s stores.Store) LibrarySource {
	id := s.ID
	if id == "" {
		id = fmt.Sprintf("legacy:%x", sha256.Sum256([]byte(s.Name+"\x00"+s.Source)))
	}
	writable := s.Writable && (s.Kind == stores.KindDir || s.Kind == stores.KindGit && s.Upstream != "")
	return LibrarySource{ID: id, Name: s.Name, Kind: string(s.Kind), Writable: writable, Branch: s.Ref, Revision: s.Commit, Upstream: s.Upstream}
}

func (c *Catalog) registration(id string) ([]stores.Store, *stores.Store, error) {
	list, err := c.Registry.List()
	if err != nil {
		return nil, nil, errors.New("source registry unavailable")
	}
	for i, s := range list {
		if stores.ValidName(s.Name) && id == registered(s).ID && !harnesskit.SensitiveText(s.Name+" "+s.Ref) {
			return list, &list[i], nil
		}
	}
	return nil, nil, errors.New("unknown Source")
}

func realDir(dir string) bool {
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil || canonical != dir || !filepath.IsAbs(dir) {
		return false
	}
	fi, err := os.Lstat(dir)
	return err == nil && fi.IsDir()
}

func directory(base, dir string, writable bool) bool {
	rel, err := filepath.Rel(base, dir)
	if err != nil || !safePath(rel) || !realDir(dir) {
		return false
	}
	if writable {
		tmp, err := os.CreateTemp(dir, ".access-")
		if err != nil {
			return false
		}
		tmp.Close()
		return os.Remove(tmp.Name()) == nil
	}
	return true
}

func (c *Catalog) prepare(ctx context.Context, in SourceInput) (stores.Store, error) {
	if in.Kind != "git" && in.Branch != "" || in.Writable && in.Kind != "git" && in.Kind != "dir" {
		return stores.Store{}, errors.New("unsupported source options")
	}
	switch stores.Kind(in.Kind) {
	case stores.KindDir:
		base := c.base.SourcesDir()
		if c.AllowExternalDirectories {
			base = "/"
		}
		if !directory(base, in.Address, in.Writable) {
			if c.AllowExternalDirectories {
				return stores.Store{}, errors.New("choose an existing absolute directory without symlinks or Git metadata with the requested access")
			}
			return stores.Store{}, errors.New("choose an existing directory under TARIBOY_BASE_DIR/modules/library/data/sources with the requested access")
		}
		return stores.Store{Name: in.Name, Kind: stores.KindDir, Source: in.Address, Writable: in.Writable}, nil
	case stores.KindRegistry:
		if !imgstore.ValidRegistryRef(in.Address) {
			return stores.Store{}, errors.New("invalid registry reference")
		}
		return stores.Store{Name: in.Name, Kind: stores.KindRegistry, Source: in.Address}, nil
	case stores.KindGit:
		if _, err := gitx.NormalizeURL(in.Address, c.Registry.Git.AllowLocal); err != nil || stores.IsArchiveURL(in.Address) || in.Writable && gitx.CheckRef(in.Branch) != nil {
			return stores.Store{}, errors.New("invalid Git address or branch")
		}
	case stores.KindURL:
		if !stores.IsArchiveURL(in.Address) {
			return stores.Store{}, errors.New("invalid archive URL")
		}
	default:
		return stores.Store{}, errors.New("unknown source type")
	}
	s, err := c.Registry.Materialize(ctx, in.Name, in.Address, in.Branch)
	if err != nil || string(s.Kind) != in.Kind {
		return stores.Store{}, errors.New("cannot download Source")
	}
	if in.Writable {
		if err = c.Registry.Git.PublishBranch(ctx, c.Registry.Root(s), s.Source, s.Ref, s.Commit, s.Commit, true); err != nil {
			os.RemoveAll(c.Registry.Root(s))
			return stores.Store{}, errors.New("cannot verify Git branch and push access")
		}
		s.Writable, s.Upstream = true, s.Commit
	}
	return s, nil
}

func (c *Catalog) AddSource(ctx context.Context, in SourceInput) (LibrarySource, error) {
	if !stores.ValidName(in.Name) || harnesskit.SensitiveText(in.Name+" "+in.Address+" "+in.Branch) || strings.TrimSpace(in.Address) != in.Address {
		return LibrarySource{}, errors.New("invalid or private source details")
	}
	unlock, err := c.Registry.Lock(ctx)
	if err != nil {
		return LibrarySource{}, errors.New("source registry unavailable")
	}
	defer unlock()
	list, err := c.Registry.List()
	if err != nil {
		return LibrarySource{}, errors.New("source registry unavailable")
	}
	for _, s := range list {
		if s.Name == in.Name {
			return LibrarySource{}, errors.New("source name already registered")
		}
	}
	s, err := c.prepare(ctx, in)
	if err != nil {
		return LibrarySource{}, err
	}
	s.ID = "source_" + uuid.NewString()
	if err = c.Registry.Save(append(list, s)); err != nil {
		if s.Kind == stores.KindGit || s.Kind == stores.KindURL {
			os.RemoveAll(c.Registry.Root(s))
		}
		return LibrarySource{}, errors.New("cannot register Source")
	}
	return registered(s), nil
}

func (c *Catalog) Refresh(ctx context.Context, in SourceID) (LibrarySource, error) {
	unlock, err := c.Registry.Lock(ctx)
	if err != nil {
		return LibrarySource{}, errors.New("source registry unavailable")
	}
	defer unlock()
	list, s, err := c.registration(in.SourceID)
	if err != nil {
		return LibrarySource{}, err
	}
	if s.Kind == stores.KindDir && !realDir(s.Source) {
		return LibrarySource{}, errors.New("directory unavailable")
	}
	next, err := c.Registry.RefreshLocked(ctx, list, s.Name)
	if err != nil {
		return LibrarySource{}, errors.New("cannot refresh Source, check access, local edits and unpublished commits")
	}
	return registered(next), nil
}

func (c *Catalog) RemoveSource(ctx context.Context, in SourceID) (LibrarySource, error) {
	if !in.Confirmed {
		return LibrarySource{}, errors.New("confirm source removal")
	}
	unlock, err := c.Registry.Lock(ctx)
	if err != nil {
		return LibrarySource{}, errors.New("source registry unavailable")
	}
	defer unlock()
	list, s, err := c.registration(in.SourceID)
	if err != nil {
		return LibrarySource{}, err
	}
	if err = c.Registry.RemoveLocked(ctx, list, s.Name); err != nil {
		return LibrarySource{}, errors.New("cannot remove Source, check local edits and unpublished commits")
	}
	return registered(*s), nil
}

func (c *Catalog) writable(ctx context.Context, id string) (source, error) {
	if id == "my" {
		s := c.myStore()
		if err := os.Mkdir(s.Source, 0700); err != nil && !errors.Is(err, os.ErrExist) || !realDir(s.Source) {
			return source{}, errors.New("cannot access My Library")
		}
		return source{LibrarySource: LibrarySource{ID: id, Name: s.Name, Kind: "local", Writable: true}, store: s}, nil
	}
	_, s, err := c.registration(id)
	if err != nil || !registered(*s).Writable {
		return source{}, errors.New("read-only source")
	}
	// The restriction applies to new registrations. Existing grants survive changes.
	if s.Kind == stores.KindDir && !directory("/", s.Source, true) {
		return source{}, errors.New("directory is not writable")
	}
	if s.Kind == stores.KindGit {
		if err := c.Registry.Git.CheckCheckout(ctx, c.Registry.Root(*s), s.Source, s.Commit, false); err != nil {
			return source{}, errors.New("checkout changed or unavailable")
		}
	}
	return source{LibrarySource: registered(*s), store: *s}, nil
}

// FileRoot resolves only registered file sources and My Library.
func (c *Catalog) FileRoot(id string) (string, error) {
	if id == "my" {
		return c.myStore().Source, nil
	}
	_, s, err := c.registration(id)
	if err != nil || s.Kind == stores.KindRegistry {
		return "", errors.New("unknown file source")
	}
	return c.Registry.Root(*s), nil
}
