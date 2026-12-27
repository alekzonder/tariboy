package library

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func remoteRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+role+"_NAME", "test")
		t.Setenv("GIT_"+role+"_EMAIL", "test@example.org")
	}
	dir, remote := t.TempDir(), t.TempDir()
	git(t, dir, "init", "-b", "main")
	put(t, dir, "SKILL.md", "---\nname: review\ndescription: Read changes\n---\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "initial")
	git(t, dir, "tag", "v1")
	git(t, dir, "clone", "--bare", ".", remote)
	return remote
}

func TestLibraryPublish(t *testing.T) {
	ctx := t.Context()
	c := New(t.TempDir(), nil)
	c.Registry.Git.AllowLocal = true
	remote := remoteRepo(t)
	add := SourceInput{Kind: "git", Name: "team", Address: "file://" + remote, Branch: "v1", Writable: true}
	if _, err := c.AddSource(ctx, add); err == nil {
		t.Fatal("writable tag")
	}
	add.Branch = "main"
	s, err := c.AddSource(ctx, add)
	if err != nil {
		t.Fatal(err)
	}
	store, err := c.Registry.Get("team")
	if err != nil {
		t.Fatal(err)
	}
	root := c.Registry.Root(store)
	put(t, root, ".git/hooks/pre-commit", "#!/bin/sh\nexit 1")
	put(t, root, "foreign", "other")
	git(t, root, "add", "foreign")
	ref := list(t, c, LibraryQuery{SourceID: s.ID}).Entries[0].Ref
	draft := ResourceDraft{SourceID: s.ID, Kind: "skill", Path: ref.Path, ExpectedRevision: ref.Revision, Name: "review", Files: []ResourceFile{{Path: "SKILL.md", Content: "---\nname: review\ndescription: Edit\n---\n"}}}
	saved, err := c.Save(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.Inspect(ctx, saved.Ref)
	if err != nil || info.Head != store.Commit || info.Upstream != store.Commit || len(info.Changes) != 1 {
		t.Fatal(info, err)
	}
	req := CommitRequest{Ref: saved.Ref, ExpectedRevision: info.Head, Paths: []string{".git/config"}, Message: "change"}
	if _, err := c.Commit(ctx, req); err == nil {
		t.Fatal("committed unsafe path")
	}
	req.Paths = []string{"SKILL.md"}
	git(t, root, "commit", "--no-verify", "-m", "foreign")
	if _, err := c.Commit(ctx, req); err == nil {
		t.Fatal("committed over changed HEAD")
	}
	git(t, root, "reset", "--soft", store.Commit)
	result, err := c.Commit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if git(t, root, "diff", "--cached", "--name-only") != "foreign" || git(t, root, "diff", "--name-only", store.Commit, result.Commit) != "SKILL.md" || git(t, remote, "rev-parse", "HEAD") != store.Commit {
		t.Fatal("changed remote or index")
	}
	git(t, root, "restore", "--staged", "foreign")
	if err := os.Remove(filepath.Join(root, "foreign")); err != nil {
		t.Fatal(err)
	}
	verifyPush(t, c, s.ID, remote, root, store.Commit, result.Commit)
}

func verifyPush(t *testing.T, c *Catalog, sourceID, remote, root, head, commit string) {
	t.Helper()
	ctx := t.Context()
	id := SourceID{SourceID: sourceID, Confirmed: true}
	if _, err := c.Refresh(ctx, id); err == nil {
		t.Fatal("refresh lost commit")
	}
	if _, err := c.RemoveSource(ctx, id); err == nil {
		t.Fatal("remove lost commit")
	}
	push := PushRequest{SourceID: sourceID, Commit: commit, Branch: "main", ExpectedHead: head}
	other := git(t, remote, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "remote")
	git(t, remote, "update-ref", "refs/heads/main", other)
	if _, err := c.Push(ctx, push); err == nil || git(t, root, "rev-parse", "HEAD") != commit {
		t.Fatal("push conflict or lost commit")
	}
	git(t, remote, "update-ref", "refs/heads/main", head)
	if _, err := c.Push(ctx, push); err != nil || git(t, remote, "rev-parse", "HEAD") != commit {
		t.Fatal(err)
	}
	put(t, root, "new", "untracked")
	if err := c.Registry.Remove("team"); err == nil {
		t.Fatal("lost untracked changes")
	}
	if err := os.Remove(filepath.Join(root, "new")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveSource(ctx, id); err != nil {
		t.Fatal(err)
	}
}

func TestLibraryPublishCopy(t *testing.T) {
	ctx := t.Context()
	c := New(t.TempDir(), nil)
	c.Registry.Git.AllowLocal = true
	remote := remoteRepo(t)
	src, err := c.AddSource(ctx, SourceInput{Kind: "git", Name: "publish", Address: "file://" + remote, Branch: "main", Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	put(t, c.myStore().Source, "images/demo/Tariboyfile.yaml", "schema_version: 4\n")
	put(t, c.myStore().Source, "images/demo/bin/tool", "\x00\x01\xff\xfe")
	ref := list(t, c, LibraryQuery{SourceID: "my"}).Entries[0].Ref
	entry, err := c.Copy(ctx, CopyRequest{TargetID: src.ID, Ref: ref})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := c.Resolve(ctx, entry.Ref, LibraryQuery{})
	if err != nil || string(tree.body("bin/tool")) != "\x00\x01\xff\xfe" {
		t.Fatal(tree, err)
	}
	info, err := c.Inspect(ctx, entry.Ref)
	if err != nil || len(info.Changes) != 2 {
		t.Fatal(info, err)
	}
	root := filepath.Join(c.Registry.Home.StoresDir(), src.Name)
	req := CommitRequest{Ref: entry.Ref, Paths: []string{info.Changes[0].Path}, Message: "one", ExpectedRevision: info.Head}
	git(t, root, "add", req.Paths[0])
	t.Run("foreign process index", func(t *testing.T) {
		t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "foreign"))
		if _, err = c.Commit(ctx, req); err == nil {
			t.Fatal("overwrote staged selection")
		}
	})
	git(t, root, "restore", "--staged", req.Paths[0])

	result, err := c.Commit(ctx, req)
	if err != nil || git(t, root, "diff", "--name-only", info.Head, result.Commit) != req.Paths[0] {
		t.Fatal(result, err)
	}
	info, err = c.Inspect(ctx, entry.Ref)
	if err != nil || len(info.Changes) != 1 || info.Changes[0].Path != "images/demo/bin/tool" {
		t.Fatal(info, err)
	}
}

func writableGit(t *testing.T) (*Catalog, LibrarySource, string, string) {
	t.Helper()
	c := New(t.TempDir(), nil)
	c.Registry.Git.AllowLocal = true
	remote := remoteRepo(t)
	s, err := c.AddSource(t.Context(), SourceInput{Kind: "git", Name: "team", Address: "file://" + remote, Branch: "main", Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	return c, s, filepath.Join(c.Registry.Home.StoresDir(), s.Name), remote
}

func TestLibraryPublishRewrite(t *testing.T) {
	c, s, root, remote := writableGit(t)
	other := t.TempDir()
	git(t, root, "clone", "--bare", remote, other)
	url := "file://" + remote
	git(t, root, "config", "url.file://"+other+".pushInsteadOf", url)
	next := git(t, root, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "next")
	for _, dry := range []bool{true, false} {
		if err := c.Registry.Git.PublishBranch(t.Context(), root, url, s.Branch, next, s.Upstream, dry); err == nil {
			t.Errorf("accepted push rewrite, dry run %v", dry)
		}
	}
	if git(t, remote, "rev-parse", "HEAD") != s.Revision || git(t, other, "rev-parse", "HEAD") != s.Revision {
		t.Fatal("pushed to another remote")
	}
}

func TestLibraryPublishLease(t *testing.T) {
	c, s, root, remote := writableGit(t)
	url := "file://" + remote
	divergent := git(t, root, "commit-tree", "HEAD^{tree}", "-m", "unrelated")
	if err := c.Registry.Git.PublishBranch(t.Context(), root, url, s.Branch, divergent, s.Upstream, false); err == nil || git(t, remote, "rev-parse", "HEAD") != s.Revision {
		t.Fatal("non-fast-forward publication")
	}
	next := git(t, root, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "next")
	// Delete the branch after ls-remote, just before git push starts.
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	put(t, bin, "git", `#!/bin/sh
set -e
case " $* " in
 *" push "*) "$GIT_REAL" -C "$TEST_REMOTE" update-ref -d refs/heads/main ;;
esac
exec "$GIT_REAL" "$@"
`)
	t.Setenv("TEST_REMOTE", remote)
	t.Setenv("GIT_REAL", gitBin)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	if err := c.Registry.Git.PublishBranch(t.Context(), root, url, s.Branch, next, s.Upstream, false); err == nil || git(t, remote, "branch", "--list", "main") != "" {
		t.Fatal("recreated deleted branch")
	}
}

func TestLibrarySourceRefreshRollback(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions are not enforced for root")
	}
	c, s, root, remote := writableGit(t)
	next := git(t, remote, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "upstream")
	git(t, remote, "update-ref", "refs/heads/main", next)
	home := string(c.Registry.Home)
	if err := os.Chmod(home, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0700) })
	id := SourceID{SourceID: s.ID}
	if _, err := c.Refresh(t.Context(), id); err == nil {
		t.Fatal("refresh succeeded despite unwritable registry")
	}
	if git(t, root, "rev-parse", "refs/remotes/origin/main") != next {
		t.Fatal("did not fetch")
	}
	if git(t, root, "rev-parse", "HEAD") != s.Revision {
		t.Fatal("refresh left the checkout ahead of the registry")
	}
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	if updated, err := c.Refresh(t.Context(), id); err != nil || updated.Revision != next {
		t.Fatal(updated, err)
	}
}

func TestLibrarySourceRemoveLocalHistory(t *testing.T) {
	for _, kind := range []string{"stash", "branch"} {
		t.Run(kind, func(t *testing.T) {
			c, s, root, _ := writableGit(t)
			if kind == "stash" {
				put(t, root, "SKILL.md", "work")
				git(t, root, "stash", "push")
			} else {
				git(t, root, "switch", "-c", "work")
				git(t, root, "commit", "--allow-empty", "-m", "unpublished")
				git(t, root, "switch", "--detach", s.Revision)
			}
			if _, err := c.RemoveSource(t.Context(), SourceID{SourceID: s.ID, Confirmed: true}); err == nil {
				t.Fatalf("removed %s", kind)
			}
			if _, err := c.Registry.Get(s.Name); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLibrarySourceRefreshRestoresWriteProbe(t *testing.T) {
	c, s, _, _ := writableGit(t)
	list, reg, err := c.registration(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A failed push probe keeps the previously verified upstream.
	reg.Writable = false
	if err = c.Registry.Save(list); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Refresh(t.Context(), SourceID{SourceID: s.ID}); err != nil || !got.Writable {
		t.Fatal(got, err)
	}
}
