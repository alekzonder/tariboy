package image

import (
	"os"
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
		"Tariboyfile.yaml": `schema_version: 2
image_version: 1.0.0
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
	if err != nil || other.Built || other.Digest != built.Digest {
		t.Fatalf("tbox reuse: %+v %v", other, err)
	}
	for _, ref := range []string{"demo", "demo:1.0.0", "demo@" + built.Digest, built.Digest} {
		got, err := s.Inspect(ref)
		if err != nil || got.Digest != built.Digest || !slices.Equal(got.Skills, []string{"hello-skill"}) {
			t.Fatalf("inspect %s: %+v %v", ref, got, err)
		}
	}
	list, err := s.List()
	if err != nil || len(list) != 1 || !slices.Equal(list[0].Tags, []string{"1.0.0", "latest"}) {
		t.Fatalf("list %+v %v", list, err)
	}
	agent := t.TempDir()
	if _, err := s.Pin("demo", agent); err != nil {
		t.Fatal(err)
	}
	for _, tag := range built.Tags {
		if err := shared.Remove(imgstore.Ref{Name: "demo", Tag: tag}); err != nil {
			t.Fatal(err)
		}
	}
	prepared, err := Prepare(agent, built.Digest)
	if err != nil || !strings.Contains(prepared.Prompt, "compatibility fixture") || len(prepared.Descriptors) != 1 {
		t.Fatalf("prepared %+v %v", prepared, err)
	}
	info, err := os.Stat(filepath.Join(prepared.SkillsDir, "hello-skill", "scripts", "run.sh"))
	if err != nil || info.Mode()&0100 == 0 {
		t.Fatalf("script %v %v", info, err)
	}
	if err := os.WriteFile(filepath.Join(agent, "images", built.Digest+".tar.gz"), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(agent, built.Digest); err == nil {
		t.Fatal("used damaged snapshot")
	}
}

func TestRuntimeBuildKeepsCapabilities(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "Tariboyfile.yaml"), []byte("schema_version: 3\ncapabilities:\n  - name: mail\nprompts:\n  - runtime: identity\n  - file: ./prompt.md\n    only: tariboy\n  - runtime: user-prompt\n"), 0600); err != nil {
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
	agent := t.TempDir()
	if _, err := s.Pin("demo", agent); err != nil {
		t.Fatal(err)
	}
	p, err := Prepare(agent, built.Digest)
	if err != nil || !strings.Contains(p.Prompt, "private") {
		t.Fatalf("prepare %+v %v", p, err)
	}
	if !slices.Equal(p.Runtime, []string{"identity", "user-prompt"}) {
		t.Fatal(p.Runtime)
	}
	if got := p.Render(map[string]string{"identity": "bob", "user-prompt": "hello"}); got != "bob\n\nprivate\n\nhello\n\n" {
		t.Fatalf("prompt order %q", got)
	}
}
