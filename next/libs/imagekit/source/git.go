package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/fetch"
	"github.com/alekzonder/tariboy/next/libs/imagekit/fsafe"
	"github.com/alekzonder/tariboy/next/libs/imagekit/gitx"
	"github.com/alekzonder/tariboy/next/libs/imagekit/lock"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
	skill "github.com/alekzonder/tariboy/next/libs/skillkit"
)

func (r Resolver) mirrorDir(url string) string {
	return filepath.Join(r.Home.CacheDir(), "git", hexSum([]byte(url)))
}

func (r Resolver) treeDir(key, commit string) string {
	return filepath.Join(r.sourcesDir(), hexSum([]byte(key+commit)))
}

// gitCommit returns the commit to use: the pinned one, or the resolution of
// ref. A pinned commit the local mirror already holds needs no network;
// otherwise the mirror is made current first, at most once per session.
func (r Resolver) gitCommit(ctx context.Context, url, ref string, pinned *lock.Entry) (string, error) {
	mirror := r.mirrorDir(url)
	if pinned != nil && r.Git.HasCommit(ctx, mirror, pinned.Commit) {
		return pinned.Commit, nil
	}
	if err := r.refreshMirror(ctx, url, mirror); err != nil {
		return "", err
	}
	if pinned != nil {
		if !r.Git.HasCommit(ctx, mirror, pinned.Commit) {
			return "", fmt.Errorf("pinned commit %s is no longer in the repository; refresh the pinned source to lock a current commit", pinned.Commit)
		}
		return pinned.Commit, nil
	}
	return r.Git.Resolve(ctx, mirror, ref)
}

// refreshMirror fetches the mirror of url unless this session already did.
func (r Resolver) refreshMirror(ctx context.Context, url, mirror string) error {
	if r.session != nil {
		if _, done := r.session.Load(mirror); done {
			return nil
		}
	}
	fetchURL := url
	if r.RewriteURL != nil {
		fetchURL = r.RewriteURL(url)
	}
	if err := r.Git.Mirror(ctx, fetchURL, mirror); err != nil {
		return err
	}
	if r.session != nil {
		r.session.Store(mirror, true)
	}
	return nil
}

// export writes the subtree path of commit into dest and names a symbolic
// link of the repository in its error.
func (r Resolver) export(ctx context.Context, e tfile.SkillEntry, commit, dest string) error {
	err := r.Git.Export(ctx, r.mirrorDir(e.Git), commit, e.Path, dest)
	var link *fetch.LinkError
	if errors.As(err, &link) {
		at := path.Clean(path.Join(e.Path, link.Name))
		return fmt.Errorf("repository %s contains a symbolic link at %s; the image builder does not package symbolic links", gitx.DisplayAddress(e.Git), at)
	}
	return err
}

func (r Resolver) gitSkill(ctx context.Context, e tfile.SkillEntry, pinned *lock.Entry) (string, lock.Entry, error) {
	if e.Path == "." {
		// The skill is the repository root; its cache directory is named
		// after the frontmatter name of the exported SKILL.md.
		return r.gitSkillNamed(ctx, e, "", pinned)
	}
	name, err := leafName(e.Path)
	if err != nil {
		return "", lock.Entry{}, err
	}
	return r.gitSkillNamed(ctx, e, name, pinned)
}

// GitSkillAs resolves the git skill entry e like SkillDir, but the cached
// directory is named name instead of the last element of e.Path, and e.Path
// may be "." for the repository root. skills-lock.json restores use it: the
// installer names a skill by its lock key, wherever its SKILL.md lies.
func (r Resolver) GitSkillAs(ctx context.Context, e tfile.SkillEntry, name string, pinned *lock.Entry) (string, lock.Entry, error) {
	err := checkPinned(pinned)
	if err == nil {
		err = checkRepoPath(e.Path)
	}
	if err == nil && (e.Git == "" || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00")) {
		err = fmt.Errorf("invalid git skill %q named %q", e.Path, name)
	}
	var dir string
	var got lock.Entry
	if err == nil {
		dir, got, err = r.gitSkillNamed(ctx, e, name, pinned)
	}
	if err != nil {
		return "", lock.Entry{}, fmt.Errorf("skill %s: %w", address(e.Git, "", e.Path), err)
	}
	return dir, got, nil
}

func (r Resolver) gitSkillNamed(ctx context.Context, e tfile.SkillEntry, name string, pinned *lock.Entry) (string, lock.Entry, error) {
	key := lock.Key("git", e.Git, e.Path, e.Ref)
	base := lock.Entry{Kind: "git", URL: e.Git, Path: e.Path, Ref: e.Ref}
	if pinned != nil {
		final := r.treeDir(key, pinned.Commit)
		if n, sha, ok := cachedTree(final); ok && (name == "" || n == name) && sha == pinned.SHA256 {
			return filepath.Join(final, n), withPin(base, pinned), nil
		}
	}
	unlock, err := r.lockSource(e.Git)
	if err != nil {
		return "", lock.Entry{}, err
	}
	defer unlock()
	commit, err := r.gitCommit(ctx, e.Git, e.Ref, pinned)
	if err != nil {
		return "", lock.Entry{}, err
	}
	base.Commit = commit
	final := r.treeDir(key, commit)
	n, sha, ok := cachedTree(final)
	if name == "" && ok {
		name = n
	}
	if !ok || n != name || (pinned != nil && sha != pinned.SHA256) {
		if name, sha, err = r.exportTree(ctx, e, commit, name, final, pinnedHash(pinned)); err != nil {
			return "", lock.Entry{}, err
		}
	}
	base.SHA256 = sha
	return filepath.Join(final, name), base, nil
}

// exportTree replaces the cache entry final with the skill subtree of commit,
// exported through a staging directory, and returns its tree hash.
func (r Resolver) exportTree(ctx context.Context, e tfile.SkillEntry, commit, name, final, pinnedSHA string) (string, string, error) {
	stage, err := r.newStage()
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(stage)
	dir := filepath.Join(stage, name)
	if name == "" {
		dir = filepath.Join(stage, "root")
	}
	if err := r.export(ctx, e, commit, dir); err != nil {
		return "", "", err
	}
	if e.Path == "." {
		if err := dropDotDirs(dir); err != nil {
			return "", "", err
		}
	}
	if name == "" {
		if name, err = rootSkillName(dir); err != nil {
			return "", "", err
		}
		if err := os.Rename(dir, filepath.Join(stage, name)); err != nil {
			return "", "", err
		}
		dir = filepath.Join(stage, name)
	}
	sha, err := treeSHA(dir, "git:"+e.Git, pinnedSHA)
	if err != nil {
		return "", "", err
	}
	if err := writeMeta(stage, name, sha); err != nil {
		return "", "", err
	}
	if err := os.RemoveAll(final); err != nil {
		return "", "", err
	}
	return name, sha, publish(stage, final)
}

// dropDotDirs removes the top-level dot-directories of a skill exported
// from a repository root: like a root skill of any Store, it is the whole
// root except those and evals/ (which the skill package skips).
func dropDotDirs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), ".") {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// rootSkillName reads the skill name from the SKILL.md at the root of dir.
func rootSkillName(dir string) (string, error) {
	body, err := fsafe.ReadFileNoFollow(filepath.Join(dir, "SKILL.md"), 256<<10)
	if err != nil {
		return "", fmt.Errorf("repository root skill: %w", err)
	}
	name, _, err := skill.ReadMeta(body)
	if err != nil {
		return "", err
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return "", fmt.Errorf("invalid skill name %q", name)
	}
	return name, nil
}

func (r Resolver) gitPrompt(ctx context.Context, e tfile.PromptEntry, pinned *lock.Entry) (string, lock.Entry, error) {
	name, err := leafName(e.Path)
	if err != nil {
		return "", lock.Entry{}, err
	}
	key := lock.Key("git", e.Git, e.Path, e.Ref)
	base := lock.Entry{Kind: "git", URL: e.Git, Path: e.Path, Ref: e.Ref}
	if pinned != nil {
		if file := filepath.Join(r.treeDir(key, pinned.Commit), name); fileMatches(file, pinned.SHA256) {
			return file, withPin(base, pinned), nil
		}
	}
	unlock, err := r.lockSource(e.Git)
	if err != nil {
		return "", lock.Entry{}, err
	}
	defer unlock()
	commit, err := r.gitCommit(ctx, e.Git, e.Ref, pinned)
	if err != nil {
		return "", lock.Entry{}, err
	}
	body, err := r.Git.ExportFile(ctx, r.mirrorDir(e.Git), commit, e.Path, maxPromptBytes)
	if err != nil {
		return "", lock.Entry{}, err
	}
	base.Commit, base.SHA256 = commit, hexSum(body)
	if pinned != nil && pinned.SHA256 != base.SHA256 {
		return "", lock.Entry{}, fmt.Errorf("remote content changed since it was locked; %s", updateHint)
	}
	file, err := r.storeFile(r.treeDir(key, commit), name, body)
	return file, base, err
}

// storeFile publishes body as <final>/<name> through a staging directory. An
// existing entry with the same body is kept; any other is replaced.
func (r Resolver) storeFile(final, name string, body []byte) (string, error) {
	file := filepath.Join(final, name)
	if fileMatches(file, hexSum(body)) {
		return file, nil
	}
	stage, err := r.newStage()
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	if err := os.WriteFile(filepath.Join(stage, name), body, 0o644); err != nil {
		return "", err
	}
	if err := os.RemoveAll(final); err != nil {
		return "", err
	}
	return file, publish(stage, final)
}
