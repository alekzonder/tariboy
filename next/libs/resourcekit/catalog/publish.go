package library

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/gitx"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
)

type FileChange struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type CommitRequest struct {
	Ref              ResourceRef `json:"ref"`
	Paths            []string    `json:"paths"`
	Message          string      `json:"message"`
	ExpectedRevision string      `json:"expected_revision"`
}

type PushRequest struct {
	SourceID     string `json:"source_id"`
	Commit       string `json:"commit"`
	Branch       string `json:"branch"`
	ExpectedHead string `json:"expected_head"`
}

type PublishResult struct {
	Commit   string `json:"commit"`
	Branch   string `json:"branch"`
	Upstream string `json:"upstream"`
}

func reviewedFiles(t Tree) []gitx.CommitFile {
	files := make([]gitx.CommitFile, 0, len(t.Files))
	for _, f := range t.Files {
		name := filepath.Join(t.Entry.Ref.Path, f.RelativePath)
		if t.Entry.Ref.Path == "." && name != "SKILL.md" {
			continue
		}
		if safePath(name) && !privateFile(f.Body) {
			files = append(files, gitx.CommitFile{Path: name, Body: f.Body, Executable: f.Executable})
		}
	}
	return files
}

func (c *Catalog) inspectGit(ctx context.Context, s stores.Store, t Tree, info *ResourceDetail) error {
	root := c.Registry.Root(s)
	if err := c.Registry.Git.CheckCheckout(ctx, root, s.Source, s.Commit, false); err != nil {
		return errors.New("checkout revision changed")
	}
	info.Head, info.Upstream, info.Branch = s.Commit, s.Upstream, s.Ref
	if !harnesskit.SensitiveText(s.Source) {
		info.Repository = gitx.DisplayAddress(s.Source)
	}
	changes, err := c.Registry.Git.Changes(ctx, root, s.Commit, reviewedFiles(t))
	if err != nil {
		return errors.New("cannot compare checkout")
	}
	for _, f := range t.Files {
		path := filepath.Join(t.Entry.Ref.Path, f.RelativePath)
		if status := changes[path]; status != "" {
			info.Changes = append(info.Changes, FileChange{Path: path, Status: status, Size: f.Size, SHA256: f.SHA256})
		}
	}
	return nil
}

func (c *Catalog) Commit(ctx context.Context, in CommitRequest) (PublishResult, error) {
	if len(in.Paths) == 0 || strings.TrimSpace(in.Message) == "" || privateFile([]byte(in.Message)) {
		return PublishResult{}, errors.New("select files and enter a public commit message")
	}
	unlock, err := c.Registry.Lock(ctx)
	if err != nil {
		return PublishResult{}, errors.New("source unavailable")
	}
	defer unlock()
	list, s, err := c.registration(in.Ref.SourceID)
	if err != nil || s.Kind != stores.KindGit || !registered(*s).Writable || s.Commit != in.ExpectedRevision {
		return PublishResult{}, errors.New("writable Git Source and current HEAD required")
	}
	t, err := c.Resolve(ctx, in.Ref, LibraryQuery{})
	if err != nil {
		return PublishResult{}, err
	}
	var info ResourceDetail
	if err = c.inspectGit(ctx, *s, t, &info); err != nil {
		return PublishResult{}, err
	}
	available := map[string]bool{}
	for _, ch := range info.Changes {
		available[ch.Path] = true
	}
	selected := map[string]bool{}
	for _, name := range in.Paths {
		if !available[name] || selected[name] {
			return PublishResult{}, errors.New("select only reviewed changed files")
		}
		selected[name] = true
	}
	var files []gitx.CommitFile
	for _, f := range reviewedFiles(t) {
		if selected[f.Path] {
			files = append(files, f)
		}
	}
	_, err = c.Registry.Git.CommitFiles(ctx, c.Registry.Root(*s), s.Commit, in.Message, files, func(next string) error {
		s.Commit = next
		return c.Registry.Save(list)
	})
	if err != nil {
		return PublishResult{}, errors.New("cannot commit, check HEAD, staged files and Git identity")
	}
	return PublishResult{Commit: s.Commit, Branch: s.Ref, Upstream: s.Upstream}, nil
}

func (c *Catalog) Push(ctx context.Context, in PushRequest) (PublishResult, error) {
	unlock, err := c.Registry.Lock(ctx)
	if err != nil {
		return PublishResult{}, errors.New("source unavailable")
	}
	defer unlock()
	list, s, err := c.registration(in.SourceID)
	if err != nil || s.Kind != stores.KindGit || !registered(*s).Writable || s.Ref != in.Branch || s.Commit != in.Commit || s.Upstream != in.ExpectedHead || s.Commit == s.Upstream {
		return PublishResult{}, errors.New("confirm the pending commit and current remote branch")
	}
	root := c.Registry.Root(*s)
	if err = c.Registry.Git.CheckCheckout(ctx, root, s.Source, s.Commit, false); err != nil {
		return PublishResult{}, errors.New("checkout revision changed")
	}
	if err = c.Registry.Git.PublishBranch(ctx, root, s.Source, s.Ref, s.Commit, s.Upstream, false); err != nil {
		return PublishResult{}, errors.New("push refused, check access and remote history, local commit retained")
	}
	s.Upstream = s.Commit
	if err = c.Registry.Save(list); err != nil {
		return PublishResult{}, errors.New("pushed but could not save remote revision")
	}
	return PublishResult{Commit: s.Commit, Branch: s.Ref, Upstream: s.Upstream}, nil
}
