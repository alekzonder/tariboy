package build

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/skillslock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

// A Store image is confined to its Store, like tariboy's Store builds: every
// from layer, local skill, MCP directory and prompt file must lie inside
// the canonical Store root. Remote entries, and skills restored into the standalone
// cache from skills-lock.json, are exempt; local skills-lock.json sources are
// confined by the restorer. A --path build (no StoreRoot) is not confined.

// storeRoot returns the canonical Store root, or "" for a --path build.
func (j *job) storeRoot() (string, error) {
	if j.opts.StoreRoot == "" {
		return "", nil
	}
	root, err := filepath.EvalSymlinks(j.opts.StoreRoot)
	if err != nil {
		return "", fmt.Errorf("store root: %w", err)
	}
	return root, nil
}

func outsideStore(what, value string) error {
	return fmt.Errorf("%s %q points outside the Store", what, value)
}

// confineLayer runs before reading a manifest, including inherited ones.
func (j *job) confineLayer(dir string) error {
	root, err := j.storeRoot()
	if err != nil || root == "" {
		return err
	}
	if !storeContent(root, dir) {
		return outsideStore("from layer", dir)
	}
	return nil
}

// confineEntries checks the local entries as written,
// before the skills-lock.json remap. A path that cannot be located is left
// to the build, which reports it.
func (j *job) confineEntries() error {
	root, err := j.storeRoot()
	if root == "" || err != nil {
		return err
	}
	for _, s := range j.f.Skills {
		if remoteSkill(s) {
			continue
		}
		if abs, err := tfile.EntryPath(s.BaseDir, s.Dir, "skill"); err == nil && !insideStore(root, abs) {
			return outsideStore("skill", s.Dir)
		}
	}
	for _, s := range j.f.MCP {
		if !insideStore(root, filepath.Join(s.BaseDir, s.Dir)) {
			return outsideStore("mcp", s.Dir)
		}
	}
	for _, p := range j.f.Prompts {
		if remotePrompt(p) || p.File == "" {
			continue
		}
		if abs, err := tfile.EntryPath(p.BaseDir, p.File, "prompt"); err == nil && !insideStore(root, abs) {
			return outsideStore("prompt", p.File)
		}
	}
	return nil
}

// insideStore reports whether abs lies inside root, as written or, when it
// exists, after its symlinks are evaluated (the build rejects symlinked
// entry paths separately).
func insideStore(root, abs string) bool {
	if storeContent(root, abs) {
		return true
	}
	canon, err := filepath.EvalSymlinks(abs)
	return err == nil && storeContent(root, canon)
}

// A managed checkout's private Git metadata is outside the resource inventory.
func storeContent(root, file string) bool {
	rel, err := filepath.Rel(root, file)
	return err == nil && skillslock.Inside(root, file) && !strings.Contains("/"+strings.ToLower(filepath.ToSlash(rel))+"/", "/.git/")
}
