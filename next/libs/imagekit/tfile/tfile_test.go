package tfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func parseBody(t *testing.T, body string) (*File, error) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, Filename, body)
	return Parse(dir)
}

func TestParseValid(t *testing.T) {
	f, err := parseBody(t, "schema_version: 4\ncapabilities:\n  - name: mail\nskills:\n  - dir: ./s\nprompts:\n  - file: ./a.md\n")
	if err != nil {
		t.Fatal(err)
	}
	if f.SchemaVersion != 4 || f.Skills[0].BaseDir != f.Dir {
		t.Fatalf("unexpected %+v", f)
	}
	v4 := `schema_version: 4
skills:
  - git: https://example.com/r
    path: skills/x
    ref: v1
  - url: https://example.com/s.tar.gz
  - dir: ./s
  - dir: $MODULES/p
    only: tariboy
prompts:
  - git: https://example.com/r
    path: p.md
  - url: https://example.com/p.md
  - file: ./a.md
    only: tariboy
`
	f, err = parseBody(t, v4)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Skills) != 4 || f.Skills[0].Ref != "v1" || f.Skills[3].Only != "tariboy" || len(f.Prompts) != 3 {
		t.Fatalf("unexpected %+v", f)
	}
}

func TestParseRejects(t *testing.T) {
	many := "schema_version: 4\nskills:\n"
	for i := 0; i < 129; i++ {
		many += fmt.Sprintf("  - dir: ./s%d\n", i)
	}
	cases := map[string]string{
		"unknown key":          "schema_version: 4\nbogus: 1\n",
		"unknown requirement":  "schema_version: 4\nrequirements: [{name: example}]\n",
		"schema 1":             "schema_version: 1\n",
		"schema 2":             "schema_version: 2\n",
		"schema 3":             "schema_version: 3\n",
		"extends":              "schema_version: 4\nextends: [./base]\n",
		"from number":          "schema_version: 4\nfrom: 2\n",
		"empty from":           "schema_version: 4\nfrom: ''\n",
		"two documents":        "schema_version: 4\n---\nschema_version: 4\n",
		"version":              "schema_version: 4\nimage_version: 1.2.3\n",
		"dir and git":          "schema_version: 4\nskills:\n  - dir: ./s\n    git: https://x\n    path: p\n",
		"git no path":          "schema_version: 4\nskills:\n  - git: https://x\n",
		"only other":           "schema_version: 4\nskills:\n  - dir: ./s\n    only: other\n",
		"129 skills":           many,
		"removed runtime":      "schema_version: 4\nprompts: [{runtime: messages}]\n",
		"duplicate rt":         "schema_version: 4\nprompts:\n  - runtime: goal\n  - runtime: goal\n",
		"unknown rt":           "schema_version: 4\nprompts:\n  - runtime: nope\n",
		"bad from":             "schema_version: 4\nfrom: [base]\n",
		"capabilities no only": "schema_version: 4\nskills:\n  - dir: $MODULES/x\n",
		"prompt two kinds":     "schema_version: 4\nprompts:\n  - file: ./a\n    runtime: goal\n",
	}
	for name, body := range cases {
		if _, err := parseBody(t, body); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestForStandalone(t *testing.T) {
	f, err := parseBody(t, `schema_version: 4
capabilities:
  - name: mail
skills:
  - dir: ./a
  - dir: ./b
    only: tariboy
prompts:
  - file: ./a.md
  - file: ./b.md
    only: tariboy
`)
	if err != nil {
		t.Fatal(err)
	}
	g := f.ForStandalone()
	if len(g.Capabilities) != 0 || len(g.Skills) != 1 || g.Skills[0].Dir != "./a" || len(g.Prompts) != 1 || g.Prompts[0].File != "./a.md" {
		t.Fatalf("unexpected %+v", g)
	}
	if len(f.Skills) != 2 || len(f.Capabilities) != 1 {
		t.Fatal("ForStandalone changed the original")
	}
}

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "skills/a/SKILL.md", "x")
	write(t, dir, "skills/a/notes.md", "x")
	write(t, dir, "p.md", "x")
	write(t, dir, "sub/img/Tariboyfile.yaml", "")
	if err := os.Symlink(filepath.Join(dir, "p.md"), filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "sub/img")
	canon, _ := filepath.EvalSymlinks(dir)

	path, src, cat, err := ResolveSkillDir(SkillEntry{Dir: "../../skills/a", BaseDir: base})
	if err != nil || path != filepath.Join(canon, "skills/a") || src != "../../skills/a" || cat != "source" {
		t.Fatalf("skill: %q %q %q %v", path, src, cat, err)
	}
	_, _, cat, err = ResolveSkillDir(SkillEntry{Dir: filepath.Join(canon, "skills/a"), BaseDir: base})
	if err != nil || cat != "absolute" {
		t.Fatalf("absolute: %q %v", cat, err)
	}
	_, _, _, err = ResolveSkillDir(SkillEntry{Dir: "$MODULES/x", BaseDir: base})
	if err == nil || !strings.Contains(err.Error(), "$MODULES/x") || !strings.Contains(err.Error(), "no module root") {
		t.Fatalf("capabilities: %v", err)
	}
	if _, _, _, err = ResolveSkillDir(SkillEntry{Git: "https://x", Path: "p"}); !errors.Is(err, ErrRemoteUnsupported) {
		t.Fatalf("git: %v", err)
	}
	if _, _, _, err = ResolvePromptFile(PromptEntry{URL: "https://x"}); !errors.Is(err, ErrRemoteUnsupported) {
		t.Fatalf("url: %v", err)
	}
	if _, _, _, err = ResolvePromptFile(PromptEntry{File: "../../p.md", BaseDir: base}); err == nil {
		t.Fatal("../ prompt outside a skill must fail")
	}
	skillDirs := []string{filepath.Join(dir, "skills/a")}
	path, _, cat, err = ResolvePromptFile(PromptEntry{File: "../../skills/a/notes.md", BaseDir: base}, skillDirs...)
	if err != nil || cat != "source" || path != filepath.Join(canon, "skills/a/notes.md") {
		t.Fatalf("below skill: %q %q %v", path, cat, err)
	}
	if _, _, _, err = ResolvePromptFile(PromptEntry{File: "./link.md", BaseDir: dir}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink: %v", err)
	}
	if _, _, _, err = ResolvePromptFile(PromptEntry{File: "./p.md", BaseDir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = ResolvePromptFile(PromptEntry{File: "$MODULES/q.md", BaseDir: dir}); err == nil || !strings.Contains(err.Error(), "$MODULES/q.md") {
		t.Fatalf("prompt capabilities: %v", err)
	}
}

func TestRoleRead(t *testing.T) {
	dir := t.TempDir()
	if r, err := RoleRead(dir); r != nil || err != nil {
		t.Fatalf("missing: %v %v", r, err)
	}
	write(t, dir, "ROLE.md", "Reviewer\n")
	if r, err := RoleRead(dir); err != nil || r == nil || r.Text != "Reviewer\n" {
		t.Fatalf("role: %v %v", r, err)
	}
	write(t, dir, "ROLE.md", strings.Repeat("x", 501))
	if _, err := RoleRead(dir); err == nil {
		t.Fatal("expected a length error")
	}
}

func TestFromV4(t *testing.T) {
	if _, err := parseBody(t, "schema_version: 4\nfrom: base:dev\n"); err != nil {
		t.Fatal(err)
	}
}

func TestMCPEntryValidationAndLocations(t *testing.T) {
	const document = `schema_version: 5
skills:
  - dir: ./review
mcp:
  - name: demo
    dir: ./tools
    command: ./bin/run
    args: ["--count", "1"]
`
	f, err := parseBody(t, document)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.MCP) != 1 || f.MCP[0].BaseDir != f.Dir || f.MCP[0].Args[1] != "1" {
		t.Fatal(f.MCP)
	}
	if d := f.MCP[0].Failure(os.ErrNotExist); d.Code != "image.mcp_invalid" || d.Field != "mcp[0].dir" || d.Line != 6 || !errors.Is(d, os.ErrNotExist) {
		t.Fatalf("%+v", *d)
	}
	if d := f.Skills[0].Failure(os.ErrNotExist); d.Code != "image.skill_invalid" || d.Field != "skills[0].dir" || d.Line != 3 || !errors.Is(d, os.ErrNotExist) {
		t.Fatalf("%+v", *d)
	}
	for _, change := range [][2]string{
		{"version: 5", "version: 4"}, {"name: demo", "name: true"}, {"./tools", "../tools"}, {"./bin/run", "/bin/run"},
		{"./bin/run", "./bin/../run"}, {`"1"`, "1"}, {`"1"`, "null"}, {`"1"`, `"a\0b"`}, {`["--count", "1"]`, "null"},
		{"name: demo", "name: demo\n    dir: ./other\n    command: run\n  - name: demo"},
	} {
		if _, err := parseBody(t, strings.Replace(document, change[0], change[1], 1)); err == nil {
			t.Errorf("accepted %q", change)
		}
	}
}

func TestLayerDirsAndEntryPaths(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, child := filepath.Join(root, "base"), filepath.Join(root, "child")
	write(t, base, Filename, "schema_version: 4\n")
	write(t, child, Filename, "schema_version: 4\nfrom: ../base\n")
	dirs, err := LayerDirs(child)
	if err != nil || len(dirs) != 2 || dirs[0] != base || dirs[1] != child {
		t.Fatal(dirs, err)
	}
	if got, err := EntryPath(child, "../base", "skill"); err != nil || got != base {
		t.Fatal(got, err)
	}
	if _, err := EntryPath(child, "$MODULES/base", "skill"); err == nil {
		t.Fatal("unexpected module root")
	}
	write(t, base, Filename, "schema_version: 4\nfrom: ../child\n")
	if _, err := LayerDirs(child); err == nil {
		t.Fatal("accepted inheritance cycle")
	}
}
