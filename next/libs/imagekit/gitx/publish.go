package gitx

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// CheckCheckout binds a managed detached checkout to its registered repository
// and revision. Ignored and untracked files count as local edits on removal.
func (g Git) CheckCheckout(ctx context.Context, dir, url, head string, clean bool) error {
	meta := filepath.Join(dir, ".git")
	if real, err := filepath.EvalSymlinks(meta); err != nil || real != meta || checkCommit(head) != nil {
		return errors.New("invalid managed checkout")
	}
	for _, name := range []string{"HEAD", "index", "config", "objects", "refs"} {
		fi, err := os.Lstat(filepath.Join(meta, name))
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return errors.New("invalid managed checkout")
		}
	}
	out, err := g.run(ctx, "rev-parse", "-C", dir, "rev-parse", "--show-toplevel", "--abbrev-ref", "HEAD")
	if err != nil || string(out) != dir+"\nHEAD\n" {
		return errors.New("expected detached managed checkout")
	}
	current, err := g.revParse(ctx, gitDir(meta), "HEAD", true)
	if err != nil || current != head {
		return errors.New("checkout revision changed")
	}
	remote, err := g.run(ctx, "remote", "-C", dir, "remote", "get-url", "--all", "origin")
	if err != nil || strings.TrimSpace(string(remote)) != url {
		return errors.New("checkout remote changed")
	}
	if clean {
		out, err = g.run(ctx, "status", "-C", dir, "status", "--porcelain", "--ignored", "--untracked-files=normal")
		if err != nil || len(out) > 0 {
			return errors.New("checkout has local changes")
		}
	}
	return nil
}

// CheckLocalHistory protects work on other branches and stashes, even if
// HEAD and status match the registration. The recorded HEAD is published.
func (g Git) CheckLocalHistory(ctx context.Context, dir, head string) error {
	out, err := g.run(ctx, "rev-list", "-C", dir, "rev-list", "-1", "--all", "--not", "--remotes=origin", head)
	if err != nil || len(out) != 0 {
		return errors.New("checkout has local-only history")
	}
	out, err = g.run(ctx, "for-each-ref", "-C", dir, "for-each-ref", "--format=%(refname)", "refs/stash")
	if err != nil || len(out) != 0 {
		return errors.New("checkout has a stash")
	}
	return nil
}

// RestoreCheckout rolls back a refresh whose registry write failed. Leave
// concurrent edits intact if the checkout no longer matches the refresh.
func (g Git) RestoreCheckout(ctx context.Context, dir, url, current, prior string) error {
	if err := g.CheckCheckout(ctx, dir, url, current, true); err != nil {
		return err
	}
	if err := checkCommit(prior); err != nil {
		return err
	}
	_, err := g.run(ctx, "checkout", "-C", dir, "checkout", "--detach", prior, "--")
	return err
}

// PublishBranch verifies the exact branch and effective push URL, including
// pushInsteadOf rewrites, before contacting the remote.
func (g Git) PublishBranch(ctx context.Context, dir, url, branch, head, upstream string, dryRun bool) error {
	normalized, err := NormalizeURL(url, g.AllowLocal)
	if err != nil || normalized != url || CheckRef(branch) != nil || checkCommit(head) != nil || checkCommit(upstream) != nil {
		return errors.New("invalid Git destination")
	}
	ref := "refs/heads/" + branch
	if _, err := g.run(ctx, "check-ref-format", "-C", dir, "check-ref-format", ref); err != nil {
		return err
	}
	out, err := g.run(ctx, "remote", "-C", dir, "remote", "get-url", "--push", "--all", "origin")
	if err != nil || string(out) != url+"\n" {
		return errors.New("checkout push destination changed")
	}
	// A precise lease makes deletion or rewind after ls-remote fail. Prove a
	// fast-forward independently before permitting that conditional update.
	if _, err := g.run(ctx, "merge-base", "-C", dir, "merge-base", "--is-ancestor", upstream, head); err != nil {
		return errors.New("expected a fast-forward")
	}
	out, err = g.run(ctx, "ls-remote", "-C", dir, "ls-remote", "--refs", "--heads", "--", url, ref)
	if err != nil || string(out) != upstream+"\t"+ref+"\n" {
		return errors.New("remote branch unavailable or changed")
	}
	args := []string{"-C", dir, "push", "--no-follow-tags", "--recurse-submodules=no", "--force-with-lease=" + ref + ":" + upstream}
	if dryRun {
		args = append(args, "--dry-run")
	}
	_, err = g.run(ctx, "push", append(args, "--", "origin", head+":"+ref)...)
	return err
}

// CommitFile is the exact reviewed content of one repository-relative path.
type CommitFile struct {
	Path       string
	Body       []byte
	Executable bool
}

// input feeds Git plumbing bytes without shell expansion, filters or a reread
// from the mutable worktree.
func (g Git) input(ctx context.Context, dir string, data []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, g.timeout())
	defer cancel()
	cmd := g.command(ctx, append([]string{"-C", dir}, args...)...)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (g Git) newCommit(ctx context.Context, dir, head, message string, files []CommitFile) (string, error) {
	tmp, err := os.MkdirTemp(filepath.Join(dir, ".git"), "review-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	g.Env = append(g.Env, "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	if _, err = g.run(ctx, "read-tree", "-C", dir, "read-tree", head); err != nil {
		return "", err
	}
	var index bytes.Buffer
	for _, file := range files {
		hash, err := g.input(ctx, dir, file.Body, "hash-object", "-w", "--stdin")
		if err != nil || checkCommit(hash) != nil {
			return "", errors.New("cannot store reviewed file")
		}
		mode := "100644"
		if file.Executable {
			mode = "100755"
		}
		index.WriteString(mode + " " + hash + "\t" + file.Path + "\x00")
	}
	if _, err = g.input(ctx, dir, index.Bytes(), "update-index", "--add", "-z", "--index-info"); err != nil {
		return "", err
	}
	tree, err := g.input(ctx, dir, nil, "write-tree")
	if err != nil || checkCommit(tree) != nil {
		return "", errors.New("cannot prepare reviewed tree")
	}
	return g.input(ctx, dir, []byte(message+"\n"), "commit-tree", tree, "-p", head)
}

// CommitFiles constructs the commit with a private index. Update only the
// reviewed entries of the real index, holding its lock until HEAD is recorded.
func (g Git) CommitFiles(ctx context.Context, dir, head, message string, files []CommitFile, record func(string) error) (string, error) {
	index := filepath.Join(dir, ".git", "index")
	lock := index + ".lock"
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer os.Remove(lock)
	old, err := os.Open(index)
	if err != nil {
		f.Close()
		return "", err
	}
	_, err = io.Copy(f, old)
	old.Close()
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return "", errors.New("cannot copy index")
	}
	var paths []string
	for _, file := range files {
		if !filepath.IsLocal(file.Path) || filepath.Clean(file.Path) != file.Path || strings.Contains("/"+strings.ToLower(file.Path)+"/", "/.git/") {
			return "", errors.New("invalid path")
		}
		paths = append(paths, file.Path)
	}
	diff := []string{"-C", dir, "--literal-pathspecs", "diff", "--quiet", "--cached", head, "--"}
	if _, err = g.run(ctx, "diff", append(diff, paths...)...); err != nil {
		return "", errors.New("selected files already staged")
	}
	next, err := g.newCommit(ctx, dir, head, message, files)
	if err != nil || checkCommit(next) != nil {
		return "", errors.New("cannot create Git commit")
	}
	update := g
	update.Env = append(update.Env, "GIT_INDEX_FILE="+lock)
	reset := []string{"-C", dir, "--literal-pathspecs", "reset", "-q", next, "--"}
	if _, err = update.run(ctx, "reset", append(reset, paths...)...); err != nil {
		return "", err
	}
	if _, err = g.run(ctx, "update-ref", "-C", dir, "update-ref", "--no-deref", "HEAD", next, head); err != nil {
		return "", err
	}
	if err = record(next); err != nil {
		_, _ = g.run(context.WithoutCancel(ctx), "update-ref", "-C", dir, "update-ref", "--no-deref", "HEAD", head, next)
		return "", err
	}
	return next, os.Rename(lock, index)
}

// Changes compares only the pinned file bytes and executable bits with HEAD.
// It deliberately ignores the worktree and the user's index.
func (g Git) Changes(ctx context.Context, dir, head string, files []CommitFile) (map[string]string, error) {
	if checkCommit(head) != nil {
		return nil, errors.New("invalid commit")
	}
	args := []string{"-C", dir, "--literal-pathspecs", "ls-tree", "-z", head, "--"}
	for _, f := range files {
		args = append(args, f.Path)
	}
	out, err := g.run(ctx, "ls-tree", args...)
	if err != nil {
		return nil, err
	}
	prior := map[string]string{}
	for _, line := range strings.Split(string(out), "\x00") {
		if meta, name, ok := strings.Cut(line, "\t"); ok {
			prior[name] = meta
		}
	}
	changes := map[string]string{}
	for _, f := range files {
		mode := "100644"
		if f.Executable {
			mode = "100755"
		}
		hash := sha1.New()
		fmt.Fprintf(hash, "blob %d\x00", len(f.Body))
		hash.Write(f.Body)
		if prior[f.Path] == "" {
			changes[f.Path] = "added"
		} else if prior[f.Path] != fmt.Sprintf("%s blob %x", mode, hash.Sum(nil)) {
			changes[f.Path] = "modified"
		}
	}
	return changes, nil
}
