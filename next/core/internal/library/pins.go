package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
)

// Native lists only the installed harness's profile and project skills.
func (c *Catalog) Native(ctx context.Context, q LibraryQuery) ([]LibraryEntry, error) {
	all, _ := c.sources(q)
	var result []LibraryEntry
	for _, s := range all {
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

func Pin(base, dir string, files []skill.File) error {
	path, err := filepath.Rel(base, dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	return stageFiles(root, path, files, nil)
}

func Pinned(ctx context.Context, dir string, entry LibraryEntry) (Tree, error) {
	tree, err := readTree(ctx, source{}, filepath.Dir(dir), entry.Ref.Kind, dir)
	if err != nil || tree.Entry.Name != entry.Name || tree.Entry.Ref.Revision != entry.Ref.Revision {
		return Tree{}, errors.New("pinned resource changed or unavailable")
	}
	tree.Entry = entry
	return tree, nil
}
