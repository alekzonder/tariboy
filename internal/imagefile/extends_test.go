package imagefile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func skillMD(name, body string) string {
	return "---\nname: " + name + "\ndescription: " + name + " skill\n---\n" + body + "\n"
}

func TestLayersOrdersParentsFirstAndVisitsSharedAncestorOnce(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"base/Tariboyfile.yaml":  "schema_version: 2\ncapabilities: []\nskills: []\nprompts: []\n",
		"a/Tariboyfile.yaml":     "schema_version: 2\nextends: [../base]\ncapabilities: []\nskills: []\nprompts: []\n",
		"b/Tariboyfile.yaml":     "schema_version: 2\nextends: [../base]\ncapabilities: []\nskills: []\nprompts: []\n",
		"child/Tariboyfile.yaml": "schema_version: 2\nextends: [../a, ../b]\ncapabilities: []\nskills: []\nprompts: []\n",
	})
	got, err := Layers(filepath.Join(root, "child"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, dir := range got {
		names = append(names, filepath.Base(dir))
	}
	if want := []string{"base", "a", "b", "child"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("layers = %v, want %v", names, want)
	}
}

func TestLayersRejectsCyclesAndMissingParents(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"a/Tariboyfile.yaml":        "schema_version: 2\nextends: [../b]\ncapabilities: []\nskills: []\nprompts: []\n",
		"b/Tariboyfile.yaml":        "schema_version: 2\nextends: [../a]\ncapabilities: []\nskills: []\nprompts: []\n",
		"orphan/Tariboyfile.yaml":   "schema_version: 2\nextends: [../missing]\ncapabilities: []\nskills: []\nprompts: []\n",
		"relative/Tariboyfile.yaml": "schema_version: 2\nextends: [a]\ncapabilities: []\nskills: []\nprompts: []\n",
	})
	for dir, want := range map[string]string{"a": "cycle", "orphan": "missing", "relative": "./, ../"} {
		if _, err := Layers(filepath.Join(root, dir)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("Layers(%s) error = %v, want %q", dir, err, want)
		}
	}
}

func TestAssembleMergesLayersInOrder(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"parent/Tariboyfile.yaml": `schema_version: 2
image_version: 1.0.0
capabilities: [{name: whoami}]
skills: [{dir: ./skills/demo}, {dir: ./skills/keep}]
prompts: [{file: ./instructions.md}, {runtime: identity}, {file: ./shared.md}]
`,
		"parent/instructions.md":        "parent",
		"parent/shared.md":              "shared",
		"parent/skills/demo/SKILL.md":   skillMD("demo", "parent version"),
		"parent/skills/demo/parent.txt": "parent only",
		"parent/skills/keep/SKILL.md":   skillMD("keep", "keep"),
		"child/Tariboyfile.yaml": `schema_version: 2
image_version: 2.0.0
extends: [../parent]
capabilities: [{name: whoami}, {name: context}]
skills: [{dir: ./skills/demo}]
prompts: [{file: ./instructions.md}, {runtime: identity}, {file: ./copy.md}]
`,
		"child/instructions.md":      "child",
		"child/copy.md":              "shared",
		"child/skills/demo/SKILL.md": skillMD("demo", "child version"),
	})
	dir, cleanup, err := Assemble(filepath.Join(root, "child"), t.TempDir(), ResolveRoots{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	got, err := ParseV2(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.ImageVersion != "2.0.0" || len(got.Extends) != 0 {
		t.Fatalf("assembled header = %q %v", got.ImageVersion, got.Extends)
	}
	if want := []V2Capability{{Name: "whoami"}, {Name: "context"}}; !reflect.DeepEqual(got.Capabilities, want) {
		t.Fatalf("capabilities = %#v", got.Capabilities)
	}
	if want := []SkillEntry{{Dir: "./skills/keep"}, {Dir: "./skills/demo"}}; !reflect.DeepEqual(got.Skills, want) {
		t.Fatalf("skills = %#v", got.Skills)
	}
	want := []PromptEntry{
		{File: "./.tariboy-extends/0/instructions.md"},
		{Runtime: "identity"},
		{File: "./.tariboy-extends/0/shared.md"},
		{File: "./.tariboy-extends/1/instructions.md"},
	}
	if !reflect.DeepEqual(got.Prompts, want) {
		t.Fatalf("prompts = %#v, want %#v", got.Prompts, want)
	}
	for rel, body := range map[string]string{
		".tariboy-extends/0/instructions.md": "parent",
		".tariboy-extends/1/instructions.md": "child",
		"skills/demo/SKILL.md":               skillMD("demo", "child version"),
	} {
		if data, err := os.ReadFile(filepath.Join(dir, rel)); err != nil || string(data) != body {
			t.Fatalf("%s = %q, %v; want %q", rel, data, err, body)
		}
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("build directory survived cleanup: %v", err)
	}
}

func TestAssembleReportsInheritedFileBlockingDirectory(t *testing.T) {
	t.Parallel()
	root, staging := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{
		"parent/Tariboyfile.yaml": "schema_version: 2\n",
		"parent/assets/docs":      "file",
		"child/Tariboyfile.yaml":  "schema_version: 2\nextends: [../parent]\n",
		"child/assets/docs/a.md":  "child",
	})
	_, _, err := Assemble(filepath.Join(root, "child"), staging, ResolveRoots{})
	var private *StagingError
	if err == nil || errors.As(err, &private) || !strings.Contains(err.Error(), "assets/docs") || strings.Contains(err.Error(), staging) {
		t.Fatalf("want source conflict at assets/docs without staging paths, got %v", err)
	}
}

func TestAssembleInstallsEachLayerLockInTheBuildDirectory(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"parent/Tariboyfile.yaml":     "schema_version: 2\ncapabilities: []\nskills: [{dir: ./.agents/skills/demo}]\nprompts: []\n",
		"parent/skills-lock.json":     `{"version":1,"skills":{"demo":{"source":"./skills/demo","sourceType":"local"}}}`,
		"parent/skills/demo/SKILL.md": skillMD("demo", "parent"),
		"child/Tariboyfile.yaml":      "schema_version: 2\nextends: [../parent]\ncapabilities: []\nskills: [{dir: ./.agents/skills/demo}, {dir: ../outside}]\nprompts: []\n",
		"child/skills-lock.json":      `{"version":1,"skills":{"demo":{"source":"./skills/demo","sourceType":"local"}}}`,
		"child/skills/demo/SKILL.md":  skillMD("demo", "child"),
		"outside/SKILL.md":            skillMD("outside", "outside"),
	})
	layers, err := Layers(filepath.Join(root, "child"))
	if err != nil {
		t.Fatal(err)
	}
	staged, remove, err := StageLocks(t.Context(), layers, t.TempDir(), t.TempDir(), io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	dir, cleanup, err := Assemble(staged, t.TempDir(), ResolveRoots{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, err := os.Stat(filepath.Join(dir, "skills-lock.json")); !os.IsNotExist(err) {
		t.Fatalf("lock survived assembly: %v", err)
	}
	got, err := ParseV2(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []SkillEntry{{Dir: "./.agents/skills/demo"}, {Dir: filepath.Join(filepath.Dir(staged), "outside")}}
	if !reflect.DeepEqual(got.Skills, want) {
		t.Fatalf("skills = %#v, want %#v", got.Skills, want)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, ".agents/skills/demo/SKILL.md")); !strings.Contains(string(data), "child") {
		t.Fatalf("demo skill = %q, want the child install", data)
	}
}

func TestAssembleDoesNotInheritRole(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"parent/Tariboyfile.yaml": "schema_version: 2\ncapabilities: []\nskills: []\nprompts: []\n",
		"parent/ROLE.md":          "parent role",
		"bare/Tariboyfile.yaml":   "schema_version: 2\nextends: [../parent]\ncapabilities: []\nskills: []\nprompts: []\n",
		"own/Tariboyfile.yaml":    "schema_version: 2\nextends: [../parent]\ncapabilities: []\nskills: []\nprompts: []\n",
		"own/ROLE.md":             "child role",
	})
	dir, cleanup, err := Assemble(filepath.Join(root, "bare"), t.TempDir(), ResolveRoots{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if _, err := os.Lstat(filepath.Join(dir, "ROLE.md")); !os.IsNotExist(err) {
		t.Fatalf("parent ROLE.md was inherited: %v", err)
	}
	dir, cleanup2, err := Assemble(filepath.Join(root, "own"), t.TempDir(), ResolveRoots{})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup2()
	if data, err := os.ReadFile(filepath.Join(dir, "ROLE.md")); err != nil || string(data) != "child role" {
		t.Fatalf("ROLE.md = %q, %v; want the child's", data, err)
	}
}
