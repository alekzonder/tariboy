package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const GitHubSkillLock = `{"version":1,"skills":{"demo":{"sourceType":"github","source":"example/skills","skillPath":"SKILL.md","computedHash":"29ee806f6448914649253b8def7b6af8c79cd0de131dca2413ff488aa4d7b649"}}}`

// SkillGit serves GitHubSkillLock from a local repository. It runs beforeFetch
// at each fetch and returns the directory containing the fetch trace.
func SkillGit(t *testing.T, beforeFetch string) string {
	t.Helper()
	bin := t.TempDir()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(bin, "real-git")); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(bin, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "SKILL.md"), []byte("---\nname: demo\ndescription: Test\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"add", "."},
		{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", "test"},
	} {
		cmd := exec.CommandContext(t.Context(), git, args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	script := `#!/bin/sh
set -eu
bin=${0%/*}
case " $* " in
  *" fetch "*)
    echo run >> "$bin/trace"
    ` + beforeFetch + `
    ;;
esac
export GIT_ALLOW_PROTOCOL=file
exec "$bin/real-git" -c "url.file://$bin/repo.insteadOf=https://github.com/example/skills.git" "$@"
`
	if err := WriteExecutable(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin
}
