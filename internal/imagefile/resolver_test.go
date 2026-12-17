package imagefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolvePromptFileSupportsEveryPathForm(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(base, "source")
	roots := ResolveRoots{Modules: filepath.Join(base, "modules")}
	paths := map[string]string{
		"./local.md":                source,
		"$MODULES/acme/1/prompt.md": roots.Modules,
	}
	for value, root := range paths {
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(value)
		if value[0] == '$' {
			name = filepath.Base(value)
		}
		if value == "$MODULES/acme/1/prompt.md" {
			if err := os.MkdirAll(filepath.Join(root, "acme", "1"), 0o700); err != nil {
				t.Fatal(err)
			}
			root = filepath.Join(root, "acme", "1")
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	abs := filepath.Join(base, "absolute.md")
	if err := os.WriteFile(abs, []byte("absolute"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths[abs] = ""
	wantCategory := map[string]string{"./local.md": "source", "$MODULES/acme/1/prompt.md": "module", abs: "absolute"}
	for value := range paths {
		got, err := ResolvePromptFile(source, value, roots)
		if err != nil {
			t.Fatalf("%s: %v", value, err)
		}
		if got.Source != value || got.Category != wantCategory[value] || got.Size <= 0 || got.SHA256 == "" || !filepath.IsAbs(got.Path) {
			t.Fatalf("%s => %#v", value, got)
		}
	}
}

func TestResolvePromptFileRejectsFrozenSkillMemberSymlink(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	skill := filepath.Join(base, "snapshot", "review")
	if err := os.MkdirAll(skill, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "prompt.md"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(skill, "references")); err != nil {
		t.Fatal(err)
	}
	roots := ResolveRoots{SourceSkills: map[string]string{"./skills/review": skill}}
	if _, err := ResolvePromptFile(source, "./skills/review/references/prompt.md", roots); err == nil {
		t.Fatal("accepted frozen skill member symlink")
	}
}

func TestResolvePromptFileRejectsUnsafeInputs(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "secret.md")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(source, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	roots := ResolveRoots{Modules: filepath.Join(base, "modules")}
	for _, value := range []string{"relative.md", "../secret.md", "./missing.md", "./link.md", "./dir", "$STORE/shared.md", "$CURRENT_VERSION_STORE/builtin.md", "$UNKNOWN/x.md", "$STORE"} {
		if _, err := ResolvePromptFile(source, value, roots); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
	roots.SourceSkills = map[string]string{"../../skills/loop": filepath.Join(base, "skills", "loop")}
	if _, err := ResolvePromptFile(source, "../../skills/other/secret.md", roots); err == nil {
		t.Fatal("accepted prompt from an undeclared sibling skill")
	}
}

func TestResolveSourceRootSymlink(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	selected := filepath.Join(base, "selected")
	if err := os.MkdirAll(filepath.Join(actual, "skills", "local"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actual, "prompt.md"), []byte("prompt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actual, "skills", "local", "SKILL.md"), []byte("skill"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(actual, selected); err != nil {
		t.Fatal(err)
	}

	prompt, err := ResolvePromptFile(selected, "./prompt.md", ResolveRoots{})
	if err != nil {
		t.Fatal(err)
	}
	wantPrompt, err := filepath.EvalSymlinks(filepath.Join(actual, "prompt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := prompt.Path, wantPrompt; got != want {
		t.Fatalf("prompt path = %q, want %q", got, want)
	}
	skill, err := ResolveSkillDirectory(selected, "./skills/local", ResolveRoots{})
	if err != nil {
		t.Fatal(err)
	}
	wantSkill, err := filepath.EvalSymlinks(filepath.Join(actual, "skills", "local"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := skill.Path, wantSkill; got != want {
		t.Fatalf("skill path = %q, want %q", got, want)
	}
}

func TestResolveSkillDirectorySupportsEveryPathForm(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	roots := ResolveRoots{Modules: filepath.Join(base, "modules")}
	tests := []struct {
		value    string
		path     string
		category string
	}{
		{"./skills/local", filepath.Join(source, "skills", "local"), "source"},
		{"../skills/shared", filepath.Join(base, "skills", "shared"), "source"},
		{"./../skills/shared", filepath.Join(base, "skills", "shared"), "source"},
		{"$MODULES/acme/1/skills/module", filepath.Join(roots.Modules, "acme", "1", "skills", "module"), "module"},
		{filepath.Join(base, "absolute"), filepath.Join(base, "absolute"), "absolute"},
	}
	for _, tc := range tests {
		if err := os.MkdirAll(tc.path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tc.path, "SKILL.md"), []byte("skill"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ResolveSkillDirectory(source, tc.value, roots)
		if err != nil {
			t.Fatalf("ResolveSkillDirectory(%q): %v", tc.value, err)
		}
		wantPath, err := filepath.Abs(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Path != wantPath || got.Source != tc.value || got.Category != tc.category {
			t.Fatalf("ResolveSkillDirectory(%q) = %#v", tc.value, got)
		}
	}
}

func TestResolveSkillDirectoryRejectsUnsafeInputs(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(base, "source")
	capabilities := filepath.Join(base, "modules")
	for _, dir := range []string{source, capabilities} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(source, "linked")); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(source, "regular")
	if err := os.WriteFile(regular, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	roots := ResolveRoots{Modules: capabilities}
	for _, value := range []string{"", "$HOME/x", "$MODULES", "$MODULES/../outside", "$STORE/skills/shared", "$CURRENT_VERSION_STORE/skills/builtin", "./missing", "./linked", "./regular"} {
		if _, err := ResolveSkillDirectory(source, value, roots); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
