package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

func TestSharedBuildAndPin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "images")
	s := Store{Dir: dir}
	shared := imgstore.Store{Dir: dir, Shared: true}
	src := t.TempDir()
	for path, body := range map[string]string{
		"Tariboyfile.yaml": `schema_version: 4
skills:
  - dir: ./skills/hello-skill
prompts:
  - file: ./hello.md
`,
		"hello.md":                          "compatibility fixture",
		"skills/hello-skill/SKILL.md":       "---\nname: hello-skill\ndescription: Greet someone.\n---\n",
		"skills/hello-skill/scripts/run.sh": "#!/bin/sh\nexit 0\n",
	} {
		path = filepath.Join(src, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	built, err := s.Build(src, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := build.Build(build.Options{SourceDir: src, Name: "demo", Store: shared})
	if err != nil || other.Digest != built.Digest {
		t.Fatalf("local store reuse: %+v %v", other, err)
	}
	for _, ref := range []string{"demo", "demo:latest", "demo@sha256:" + built.Digest, "sha256:" + built.Digest} {
		got, err := s.Inspect(ref)
		if err != nil || got.Digest != built.Digest || !slices.Equal(got.Skills, []string{"hello-skill"}) {
			t.Fatalf("inspect %s: %+v %v", ref, got, err)
		}
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || !slices.Equal(list[0].Tags, []string{"latest"}) {
		t.Fatalf("list %+v %v", list, err)
	}
	for _, tag := range built.Tags {
		if err := shared.Remove(imgstore.Ref{Name: "demo", Tag: tag}); err != nil {
			t.Fatal(err)
		}
	}
	prepared, err := s.Prepare(built.Digest)
	if err != nil || !strings.Contains(prepared.Render(), "compatibility fixture") || len(prepared.Descriptors) != 1 {
		t.Fatalf("prepared %+v %v", prepared, err)
	}
	info, err := os.Stat(filepath.Join(prepared.SkillsDir, "hello-skill", "scripts", "run.sh"))
	if err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("script %v %v", info, err)
	}
}

func TestRuntimeBuildKeepsCapabilities(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 4\ncapabilities:\n  - name: mail\nprompts:\n  - file: ./prompt.md\n    only: tariboy\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "prompt.md"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	s := Store{Dir: filepath.Join(t.TempDir(), "images")}
	built, err := s.Build(src, "demo", nil)
	if err != nil || !slices.Equal(built.Capabilities, []string{"mail"}) {
		t.Fatalf("build %+v %v", built, err)
	}
	p, err := s.Prepare(built.Digest)
	if err != nil || !strings.Contains(p.Render(), "private") {
		t.Fatalf("prepare %+v %v", p, err)
	}
	if got := p.Render(); got != "private\n\n" {
		t.Fatalf("prompt order %q", got)
	}
}

func TestInvalidReferencesLeaveTagsIntact(t *testing.T) {
	t.Parallel()
	s := Store{Dir: filepath.Join(t.TempDir(), "images")}
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	built, err := s.Build(src, "demo", []string{"stable", "latest"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(t.Context(), "demo:stable", "local:tag"); err == nil {
		t.Fatal("accepted push without a registry")
	}
	if _, err := s.Pull(t.Context(), "demo:latest", nil); err == nil {
		t.Fatal("accepted pull without a registry")
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Digest != built.Digest || !slices.Equal(list[0].Tags, []string{"latest", "stable"}) {
		t.Fatalf("unexpected tags after failed transfers: %+v, %v", list, err)
	}
}

func TestBuildGitSkillOffline(t *testing.T) {
	home, src, repo := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	// Serve a disposable repository through Git's SSH transport without a network.
	t.Setenv("TEST_REPO", repo)
	t.Setenv("GIT_SSH_COMMAND", `sh -c 'exec git upload-pack "$TEST_REPO"'`)
	t.Setenv("GIT_SSH_VARIANT", "ssh")
	if err := os.WriteFile(filepath.Join(repo, "SKILL.md"), []byte("---\nname: hello\ndescription: Say hello\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-b", "main"}, {"add", "SKILL.md"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "hello"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
	}
	manifest := "schema_version: 4\nskills:\n  - git: ssh://git@example.invalid/demo\n    path: .\n"
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	s := Store{Dir: filepath.Join(home, "images")}
	first, err := s.Build(src, "demo", nil)
	if err != nil || !slices.Equal(first.Skills, []string{"hello"}) {
		t.Fatalf("initial build: %+v %v", first, err)
	}
	if _, err := os.Stat(filepath.Join(src, "tariboy-skills-lock.json")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	second, err := s.BuildContext(t.Context(), src, "demo", nil, true, nil)
	if err != nil || second.Digest != first.Digest {
		t.Fatalf("offline rebuild: %+v %v", second, err)
	}
}
