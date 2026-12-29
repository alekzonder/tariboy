package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
)

// Native lists only the installed harness's profile and project resources.
func Native(ctx context.Context, env []string, q LibraryQuery) ([]LibraryEntry, error) {
	c := Catalog{env: env}
	all, err := c.nativeSources(ctx, q)
	if err != nil {
		return nil, err
	}
	var result []LibraryEntry
	for _, s := range all {
		if q.Kind == "" || q.Kind == "mcp" {
			result = append(result, s.servers...)
		}
		if len(s.native) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// List reports unsafe or inaccessible rows. Keep every eligible sibling for conflict checks.
		c.visit(ctx, s, q, "", func(t Tree) bool { result = append(result, t.Entry); return true })
	}
	return result, ctx.Err()
}

// Pinned reopens the recorded location without resolving a Source registration.
// Skills follow edits in place. MCP approval applies only to the exact tree.
func Pinned(ctx context.Context, dir string, entry LibraryEntry) (Tree, error) {
	unavailable := errors.New("pinned resource changed or unavailable")
	if !filepath.IsAbs(dir) {
		return Tree{}, unavailable
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return Tree{}, unavailable
	}
	root := filepath.Dir(dir)
	var src source
	if entry.Ref.Path == "." {
		root = dir
		src.store.Kind = stores.KindGit
	}
	tree, err := readTree(ctx, src, root, entry.Ref.Kind, dir)
	if err != nil || tree.Entry.Name != entry.Name || entry.Ref.Kind == "mcp" && tree.Entry.Ref.Revision != entry.Ref.Revision {
		return Tree{}, unavailable
	}
	tree.Entry.Ref.SourceID = entry.Ref.SourceID
	tree.Entry.Ref.Path = entry.Ref.Path
	tree.Entry.Writable = entry.Writable
	return tree, nil
}

// MCPSnapshot keeps a source refresh from changing an approved executable
// between validation and any later child process restart by the harness.
func MCPSnapshot(ctx context.Context, base string, tree Tree) (string, error) {
	parent := filepath.Join(base, "mcp-snapshots")
	if err := os.Mkdir(parent, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(parent); err != nil || real != parent {
		return "", errors.New("invalid MCP snapshot directory")
	}
	target := filepath.Join(parent, tree.Entry.Ref.Revision)
	dir := filepath.Join(target, tree.Entry.Name)
	if _, err := os.Lstat(target); os.IsNotExist(err) {
		stage, err := os.MkdirTemp(parent, ".stage-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(stage)
		box, err := os.OpenRoot(stage)
		if err != nil {
			return "", err
		}
		err = stageFiles(box, tree.Entry.Name, tree.Files, nil)
		box.Close()
		if err != nil {
			return "", err
		}
		if err := os.Rename(stage, target); err != nil {
			if _, statErr := os.Lstat(target); statErr != nil {
				return "", err
			}
		}
	}
	_, err := Pinned(ctx, dir, tree.Entry)
	return dir, err
}
