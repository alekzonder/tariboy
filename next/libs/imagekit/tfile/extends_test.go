package tfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadExtendsMerge(t *testing.T) {
	root := t.TempDir()
	write(t, root, "base/Tariboyfile.yaml", "schema_version: 2\nimage_version: 0.1.0\ncapabilities:\n  - name: mail\nskills:\n  - dir: ./skills/a\n  - dir: ./skills/b\nprompts:\n  - file: ./p.md\n  - runtime: goal\n")
	write(t, root, "base/p.md", "same")
	write(t, root, "child/Tariboyfile.yaml", "schema_version: 3\nimage_version: 0.2.0\nextends:\n  - ../base\ncapabilities:\n  - name: mail\n  - name: goal\nskills:\n  - dir: ./other/a\n  - git: https://x/r\n    path: skills/c\nprompts:\n  - file: ./q.md\n  - runtime: goal\n")
	write(t, root, "child/q.md", "same")
	f, err := Load(root + "/child")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Extends) != 0 || f.ImageVersion != "0.2.0" || f.SchemaVersion != 3 {
		t.Fatalf("unexpected %+v", f)
	}
	if len(f.Capabilities) != 2 || f.Capabilities[0].Name != "mail" {
		t.Fatalf("capabilities %+v", f.Capabilities)
	}
	var got []string
	for _, s := range f.Skills {
		got = append(got, s.Dir+s.Path+"@"+s.BaseDir[strings.LastIndex(s.BaseDir, "/")+1:])
	}
	want := "./skills/b@base,./other/a@child,skills/c@child"
	if strings.Join(got, ",") != want {
		t.Fatalf("skills %v", got)
	}
	// q.md has the same content as p.md, runtime goal is repeated.
	if len(f.Prompts) != 2 || f.Prompts[0].File != "./p.md" || f.Prompts[1].Runtime != "goal" {
		t.Fatalf("prompts %+v", f.Prompts)
	}
}

func TestLoadCycle(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/Tariboyfile.yaml", "schema_version: 2\nextends:\n  - ../b\n")
	write(t, root, "b/Tariboyfile.yaml", "schema_version: 2\nextends:\n  - ../a\n")
	if _, err := Load(root + "/a"); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("got %v", err)
	}
}

func chain(t *testing.T, n int) string {
	root := t.TempDir()
	for i := 0; i < n; i++ {
		body := "schema_version: 2\n"
		if i+1 < n {
			body += fmt.Sprintf("extends:\n  - ../d%d\n", i+1)
		}
		write(t, root, fmt.Sprintf("d%d/Tariboyfile.yaml", i), body)
	}
	return root + "/d0"
}

func TestLoadDepth(t *testing.T) {
	if _, err := Load(chain(t, 16)); err != nil {
		t.Fatalf("depth 16: %v", err)
	}
	if _, err := Load(chain(t, 17)); err == nil || !strings.Contains(err.Error(), "deeper") {
		t.Fatalf("depth 17: %v", err)
	}
}

func TestLoadDedupesDotDotPromptByContent(t *testing.T) {
	root := t.TempDir()
	write(t, root, "base/Tariboyfile.yaml", "schema_version: 2\nskills:\n  - dir: ./skills/x\nprompts:\n  - file: ./p.md\n")
	write(t, root, "base/p.md", "same")
	write(t, root, "base/skills/x/SKILL.md", "x")
	write(t, root, "child/Tariboyfile.yaml", "schema_version: 2\nextends:\n  - ../base\nskills:\n  - dir: ../base/skills/x\nprompts:\n  - file: ../base/skills/x/p.md\n")
	write(t, root, "base/skills/x/p.md", "same")
	f, err := Load(root + "/child")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Prompts) != 1 || f.Prompts[0].File != "./p.md" {
		t.Fatalf("prompts %+v", f.Prompts)
	}
}

func TestLoadMissingPromptIsAnError(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a/Tariboyfile.yaml", "schema_version: 2\nprompts:\n  - file: ./missing.md\n")
	if _, err := Load(root + "/a"); err == nil {
		t.Fatal("expected an error")
	}
}

// TestLoadWithRemap restores ./.agents/skills paths elsewhere: resolution and
// prompt de-duplication read the remapped files, while scope checks and the
// returned source keep the path as written.
func TestLoadWithRemap(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(root, "img")
	restored := filepath.Join(root, "cache", "a")
	write(t, img, Filename, "schema_version: 2\nskills:\n  - dir: ./.agents/skills/a\nprompts:\n  - file: ./.agents/skills/a/a.md\n  - file: ./p.md\n")
	write(t, img, "p.md", "same\n")
	write(t, restored, "SKILL.md", "x")
	write(t, restored, "a.md", "same\n")
	prefix := filepath.Join(img, ".agents", "skills", "a")
	remap := Remap(func(abs string) string {
		if abs == prefix || strings.HasPrefix(abs, prefix+string(filepath.Separator)) {
			return restored + strings.TrimPrefix(abs, prefix)
		}
		return abs
	})
	if _, err := Load(img); err == nil {
		t.Fatal("Load without remap: no error")
	}
	f, err := LoadWith(img, remap)
	if err != nil {
		t.Fatal(err)
	}
	// a.md and p.md have the same content, so p.md is dropped.
	if len(f.Prompts) != 1 || f.Prompts[0].File != "./.agents/skills/a/a.md" {
		t.Fatalf("prompts %+v", f.Prompts)
	}
	dir, src, category, err := ResolveSkillDirWith(f.Skills[0], f.Remap)
	if err != nil || dir != restored || src != "./.agents/skills/a" || category != "source" {
		t.Fatalf("skill %s %s %s %v", dir, src, category, err)
	}
	file, src, _, err := ResolvePromptFileWith(f.Prompts[0], f.Remap, f.SkillDirs()...)
	if err != nil || file != filepath.Join(restored, "a.md") || src != "./.agents/skills/a/a.md" {
		t.Fatalf("prompt %s %s %v", file, src, err)
	}
	if _, _, _, err := ResolveSkillDir(f.Skills[0]); err == nil {
		t.Fatal("ResolveSkillDir without remap: no error")
	}
}

// TestLoadKeepsTariboyOnlySkillDirsForPrompts pins what the build relies on
// to explain its error: Load scopes a ../ prompt against every skill,
// including one marked only: tariboy, and ForTbox drops that skill's
// directory.
func TestLoadKeepsTariboyOnlySkillDirsForPrompts(t *testing.T) {
	root := t.TempDir()
	write(t, root, "img/Tariboyfile.yaml", "schema_version: 3\nskills:\n  - dir: ../shared/beta\n    only: tariboy\nprompts:\n  - file: ../shared/beta/notes.md\n")
	write(t, root, "shared/beta/SKILL.md", "---\nname: beta\ndescription: b\n---\n")
	write(t, root, "shared/beta/notes.md", "notes")
	f, err := Load(filepath.Join(root, "img"))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.SkillDirs()) != 1 {
		t.Fatalf("skill dirs %v", f.SkillDirs())
	}
	tb := f.ForTbox()
	if len(tb.SkillDirs()) != 0 || len(tb.Prompts) != 1 {
		t.Fatalf("tbox view: dirs %v prompts %+v", tb.SkillDirs(), tb.Prompts)
	}
}

func TestWalkLayers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"base", "left", "right", "child"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	parents := map[string][]string{"child": {"../left", "../right"}, "left": {"../base"}, "right": {filepath.Join(dir, "base")}}
	walk := func() ([]string, error) {
		return WalkLayers(filepath.Join(dir, "child"), func(path string) (string, []string, error) {
			name := filepath.Base(path)
			return name, parents[name], nil
		})
	}
	got, err := walk()
	if err != nil || !slices.Equal(got, []string{"base", "left", "right", "child"}) {
		t.Fatalf("%v %v", got, err)
	}
	if err := os.Symlink("child", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	parents["base"] = []string{"../link"}
	if _, err := walk(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle: %v", err)
	}
	_, err = WalkLayers(dir, func(string) (int, []string, error) { return 0, nil, os.ErrPermission })
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("load error: %v", err)
	}
}
