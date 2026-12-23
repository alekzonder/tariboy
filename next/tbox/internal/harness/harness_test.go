package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/skill"
	"github.com/alekzonder/tariboy/next/tbox/internal/rundir"
)

// fakeHost answers LookPath from a set of installed names and Output from a
// function, and records every Output call with its extra environment.
type fakeHost struct {
	installed map[string]bool
	env       map[string]string
	output    func(env []string, name string, args []string) ([]byte, error)
	calls     [][]string
	envs      [][]string
	notes     []string
	mu        sync.Mutex
}

func (f *fakeHost) host() Host {
	return Host{
		Getenv: func(k string) string { return f.env[k] },
		LookPath: func(name string) (string, error) {
			if f.installed[name] {
				return "/fake/bin/" + name, nil
			}
			return "", errors.New("executable file not found in $PATH")
		},
		Output: func(_ context.Context, env []string, name string, args ...string) ([]byte, error) {
			f.mu.Lock()
			f.calls = append(f.calls, append([]string{name}, args...))
			f.envs = append(f.envs, env)
			f.mu.Unlock()
			if f.output == nil {
				return nil, errors.New("unexpected call")
			}
			return f.output(env, name, args)
		},
		Note: func(n string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.notes = append(f.notes, n)
		},
	}
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// twoSkillRun lays out an unpacked run directory with skills alpha and beta.
func twoSkillRun(t *testing.T, prompt string) rundir.Run {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run", "abc", "h")
	image := filepath.Join(dir, "image")
	skills := filepath.Join(image, "skills")
	writeFile(t, filepath.Join(skills, "alpha", "SKILL.md"), "---\nname: alpha\ndescription: First skill.\n---\nalpha body\n", 0o600)
	writeFile(t, filepath.Join(skills, "alpha", "scripts", "run.sh"), "#!/bin/sh\necho alpha\n", 0o700)
	writeFile(t, filepath.Join(skills, "beta", "SKILL.md"), "---\nname: beta\ndescription: Second\n  skill.\n---\nbeta body\n", 0o600)
	writeFile(t, filepath.Join(dir, "PROMPT.md"), prompt, 0o600)
	return rundir.Run{
		Dir:        dir,
		ImageDir:   image,
		SkillsDir:  skills,
		PromptPath: filepath.Join(dir, "PROMPT.md"),
		Name:       "demo",
		Tag:        "latest",
		Digest:     "abc",

		Skills: []skill.Metadata{
			{Name: "alpha", Description: "First skill.", ArchiveRoot: "skills/alpha"},
			{Name: "beta", Description: "Second\n  skill.", ArchiveRoot: "skills/beta"},
		},
	}
}

func TestNamesAndGet(t *testing.T) {
	if got := Names(); !slices.Equal(got, []string{"claude", "codex", "opencode"}) {
		t.Fatalf("names %v", got)
	}
	for _, name := range []string{"claude", "codex", "opencode"} {
		a, err := Get(name)
		if err != nil || a.Name() != name {
			t.Fatalf("get %s: %v %v", name, a, err)
		}
	}
	if _, err := Get("vim"); err == nil || !strings.Contains(err.Error(), "vim") {
		t.Fatalf("unknown harness: %v", err)
	}
}

func TestModuleName(t *testing.T) {
	cases := map[string]string{
		"demo":      "demo",
		"a.b":       "a-b",
		"my_img-2":  "my-img-2",
		"x..y":      "x--y",
		"Upper/Ü":   "-pper--",
		"0.1.0-rc1": "0-1-0-rc1",
	}
	for in, want := range cases {
		if got := moduleName(in); got != want {
			t.Errorf("moduleName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInstalledAll(t *testing.T) {
	f := &fakeHost{installed: map[string]bool{"claude": true, "codex": true, "opencode": true, "env": true}}
	if got := Installed(f.host()); !slices.Equal(got, []string{"claude", "codex", "opencode"}) {
		t.Fatalf("installed %v", got)
	}
}

func TestInstalledOnlyCodex(t *testing.T) {
	f := &fakeHost{installed: map[string]bool{"codex": true}}
	if got := Installed(f.host()); !slices.Equal(got, []string{"codex"}) {
		t.Fatalf("installed %v", got)
	}
}

func TestErrUnsupportedVersionMessage(t *testing.T) {
	err := error(ErrUnsupportedVersion{Harness: "claude", Found: "2.1.100", Minimum: "2.1.227"})
	if err.Error() != "claude 2.1.100 is not supported: version 2.1.227 or newer is required" {
		t.Fatalf("message %q", err)
	}
}

func TestParseVersion(t *testing.T) {
	cases := map[string]string{
		"2.1.325 (Claude Code)\n": "2.1.325",
		"1.19.5":                  "1.19.5",
		"v0.166.0-beta":           "0.166.0",
	}
	for in, want := range cases {
		_, got, ok := parseVersion(in)
		if !ok || got != want {
			t.Errorf("parse %q: %q %v", in, got, ok)
		}
	}
	if _, _, ok := parseVersion("nothing"); ok {
		t.Error("parsed a string without a version")
	}
}

func TestCopySkillsRejectsSymlink(t *testing.T) {
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "a", "SKILL.md"), "x", 0o600)
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "a", "link")); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(src, filepath.Join(t.TempDir(), "dst")); err == nil {
		t.Fatal("symlink copied")
	}
}

func fakeRunDir(t *testing.T, home paths.Home, digest, harness, name string) string {
	t.Helper()
	dir := filepath.Join(home.RunRoot(), name, digest, harness)
	writeFile(t, filepath.Join(dir, "PROMPT.md"), "test", 0600)
	return filepath.Dir(dir)
}

func TestCleanAllOneImage(t *testing.T) {
	f, codexDir := codexHost(t, "0.166.0")
	home := paths.Home(t.TempDir())
	prepareCodexImages(t, f, "img", "other")
	mine := fakeRunDir(t, home, "d1", "claude", "img")
	theirs := fakeRunDir(t, home, "d2", "codex", "other")
	writeFile(t, filepath.Join(home.RunRoot(), "d3", "opencode", "junk"), "x", 0o600)
	if err := CleanAll(f.host(), home, "img"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mine); !os.IsNotExist(err) {
		t.Fatalf("run dir of img kept: %v", err)
	}
	for _, kept := range []string{theirs, filepath.Join(home.RunRoot(), "d3"), filepath.Join(codexDir, "tbox-other.config.toml")} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s removed: %v", kept, err)
		}
	}
	if _, err := os.Stat(filepath.Join(codexDir, "tbox-img.config.toml")); !os.IsNotExist(err) {
		t.Fatalf("codex profile of img kept: %v", err)
	}
}

func TestCleanAllEverything(t *testing.T) {
	f, codexDir := codexHost(t, "0.166.0")
	home := paths.Home(t.TempDir())
	writeFile(t, filepath.Join(codexDir, "config.toml"), "a = 1\n", 0o600)
	prepareCodexImages(t, f, "img")
	fakeRunDir(t, home, "d1", "claude", "img")
	writeFile(t, filepath.Join(home.ImagesDir(), "keep"), "x", 0o600)
	if err := CleanAll(f.host(), home, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(home.RunRoot()); !os.IsNotExist(err) {
		t.Fatalf("run root kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home.ImagesDir(), "keep")); err != nil {
		t.Fatal("images removed")
	}
	assertCodexHomeEntries(t, codexDir, "config.toml", "plugins")
}

func TestCleanAllWithoutRunRoot(t *testing.T) {
	if err := CleanAll((&fakeHost{}).host(), paths.Home(t.TempDir()), "img"); err != nil {
		t.Fatal(err)
	}
}

func TestFailedProfileWritesCleanUpTemporaryFiles(t *testing.T) {
	home := t.TempDir()
	path := codexProfilePath(home, "demo")
	writeFile(t, filepath.Join(path, "keep"), "original", 0600)
	for _, save := range []func() error{
		func() error { return writeCodexProfile(home, "demo", []byte("new")) },
		func() error { return writeIfChanged(path, []byte("new")) },
	} {
		if err := save(); err == nil {
			t.Fatal("replaced a directory with a profile")
		}
		if entries, err := os.ReadDir(home); err != nil || len(entries) != 1 {
			t.Fatalf("temporary files left behind: %v, %v", entries, err)
		}
		if !sameFile(filepath.Join(path, "keep"), []byte("original")) {
			t.Fatal("existing directory changed")
		}
	}
}

func TestSwapDirKeepsPreviousModuleOnRenameFailure(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "module")
	path := filepath.Join(target, "skill")
	writeFile(t, path, "before", 0600)
	if err := swapDir(filepath.Join(parent, "missing"), target); err == nil {
		t.Fatal("expected rename failure")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "before" {
		t.Fatalf("previous module lost: %q, %v", data, err)
	}
}

func TestSwapDirKeepsBackupAfterFailedRestore(t *testing.T) {
	parent := t.TempDir()
	// Moving this symlink aside also makes its own parent path unreachable.
	link := filepath.Join(parent, "module")
	if err := os.Symlink(".", link); err != nil {
		t.Fatal(err)
	}
	err := swapDir(filepath.Join(parent, "missing"), filepath.Join(link, "module"))
	if err == nil || !strings.Contains(err.Error(), "previous module kept") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	sweepStaging(parent)
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 {
		t.Fatalf("backup lost: %v, %v", entries, err)
	}
	if got, err := os.Readlink(filepath.Join(parent, entries[0].Name(), "tree")); err != nil || got != "." {
		t.Fatalf("previous module lost: %q, %v", got, err)
	}
}
