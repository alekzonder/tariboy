package library

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/build"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/sources"
)

func put(t *testing.T, root, path, body string) {
	t.Helper()
	file := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func putSkill(t *testing.T, root, dir, name string) {
	t.Helper()
	put(t, root, dir+"/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: Check changes\n---\n")
}

func list(t *testing.T, c *Catalog, q LibraryQuery) LibraryPage {
	t.Helper()
	page, err := c.List(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestLibraryOpenCodeSkill(t *testing.T) {
	home := t.TempDir()
	c := New(t.TempDir(), []string{"HOME=" + home, "PATH=" + home})
	put(t, home, "opencode", "#!/bin/sh\n")
	put(t, home, ".config/opencode/skills/demo/SKILL.md", "---\nname: demo\ndescription: Check demo\nallowed-tools: [Read, Bash]\n---\n")
	page := list(t, c, LibraryQuery{})
	if len(page.Issues) != 0 || len(page.Entries) != 1 || page.Entries[0].Name != "demo" {
		t.Fatal(page)
	}
}

func TestLibrarySources(t *testing.T) {
	base, home, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	c := New(base, []string{"HOME=" + home, "PATH=" + home})
	put(t, home, "codex", "#!/bin/sh\n: > "+home+"/started")
	putSkill(t, home, ".codex/skills", "code-review")
	putSkill(t, home, ".claude/skills", "uninstalled")
	putSkill(t, cwd, ".agents/skills", "code-review")
	putSkill(t, cwd, "skills", "hidden")
	git := stores.Store{ID: "git", Name: "team", Kind: stores.KindGit, Source: "https://bad:secret@example.com/team", Ref: "main"}
	put(t, c.Registry.Root(git), "images/reviewer/Tariboyfile.yaml", "schema_version: 4\n")
	put(t, c.Registry.Root(git), "mcp/tools/Tariboyfile.yaml", "schema_version: 5\nmcp:\n  - name: tools\n    dir: ./bin\n    command: ./tool\n    args: [secret]\n")
	put(t, c.Registry.Root(git), "mcp/tools/bin/tool", "#!/bin/sh\n: > "+home+"/started")
	if err := c.Registry.Save([]stores.Store{git, {ID: "oci", Name: "public", Kind: stores.KindRegistry, Source: "example.com/team/reviewer:1.2"}, {ID: "gone", Name: "gone", Kind: stores.KindDir, Source: filepath.Join(base, "gone")}}); err != nil {
		t.Fatal(err)
	}
	q := LibraryQuery{CWD: cwd, Query: "Review"}
	page := list(t, c, q)
	matches := page.Entries
	if len(matches) != 4 {
		t.Fatal(matches)
	}
	if len(page.Issues) != 1 || page.Issues[0].SourceID != "gone" {
		t.Fatal(page.Issues)
	}
	byKind := map[string]LibraryEntry{}
	for _, e := range matches {
		if e.Ref.SourceID == "" || e.Ref.Revision == "" || !filepath.IsLocal(e.Ref.Path) || e.Writable {
			t.Fatal(e)
		}
		byKind[e.Status] = e
	}
	if byKind["remote"].Ref.Path != "example.com/team/reviewer:1.2" || byKind["source"].Ref.Path != "images/reviewer" {
		t.Fatal(matches)
	}
	q.Query = ""
	page = list(t, c, q)
	raw, _ := json.Marshal(page)
	if len(page.Entries) != 5 || strings.Contains(string(raw), "secret") {
		t.Fatalf("%s", raw)
	}
	if _, err := os.Stat(filepath.Join(home, "started")); !os.IsNotExist(err) {
		t.Fatal("program executed")
	}
	q.Query = "absent"
	if entries := list(t, c, q).Entries; len(entries) != 0 {
		t.Fatal(entries)
	}
	q.Query = "check changes"
	q.Kind = "skill"
	one := list(t, c, q).Entries
	q.CWD = t.TempDir()
	putSkill(t, q.CWD, ".agents/skills", "code-review")
	two := list(t, c, q).Entries
	if len(one) != 2 || len(two) != 2 || one[0].Ref != two[0].Ref || one[1].Ref == two[1].Ref || one[0].Ref.SourceID == one[1].Ref.SourceID {
		t.Fatal(one, two)
	}
	old := one[1].Ref
	if _, err := c.Resolve(t.Context(), old, q); err != nil {
		t.Fatal(err)
	}
	put(t, cwd, ".agents/skills/code-review/extra", "body")
	if _, err := c.Resolve(t.Context(), old, q); err == nil {
		t.Fatal("stale revision accepted")
	}
	if err := os.Symlink(home, filepath.Join(q.CWD, ".agents/skills/code-review/other")); err != nil {
		t.Fatal(err)
	}
	if got := list(t, c, q); len(got.Entries) != 1 || len(got.Issues) != 2 {
		t.Fatal(got)
	}
}

func TestLibraryLocalAndPages(t *testing.T) {
	base := t.TempDir()
	c := New(base, []string{})
	c.LocalImages = func(context.Context) ([]imgstore.Entry, error) {
		return (imgstore.Store{Dir: filepath.Join(base, "images"), Shared: true}).List()
	}
	src := t.TempDir()
	put(t, src, "Tariboyfile.yaml", "schema_version: 4\n")
	built, err := buildDemo(base, src, "trial")
	if err != nil {
		t.Fatal(err)
	}
	local := list(t, c, LibraryQuery{Kind: "image", Query: "trial"}).Entries
	if len(local) != 1 || local[0].Ref.Revision != built.Digest || local[0].Status != "ready" {
		t.Fatal(local)
	}
	for i := range 210 {
		putSkill(t, base, "library/skills", fmt.Sprintf("skill-%03d", i))
	}
	q := LibraryQuery{SourceID: "my"}
	page := list(t, c, q)
	if page.Next == "" || len(page.Entries) == 0 || !page.Entries[0].Writable {
		t.Fatal(page.Next)
	}
	q.Cursor = page.Next
	next := list(t, c, q)
	q.Cursor = next.Next
	last := list(t, c, q)
	if last.Next != "" || len(next.Entries)+len(page.Entries)+len(last.Entries) != 210 || next.Entries[0].Ref == page.Entries[0].Ref {
		t.Fatal(next.Next)
	}
}

func TestLibraryPrivateDescriptionAndScope(t *testing.T) {
	base := t.TempDir()
	c := New(base, []string{})
	put(t, base, "library/skills/tools/SKILL.md", "---\nname: tools\ndescription: read https://name:secret@example.com/info\n---\n")
	page := list(t, c, LibraryQuery{})
	if len(page.Entries) != 1 || strings.Contains(page.Entries[0].Description, "secret") {
		t.Fatal(page)
	}
	ref := page.Entries[0].Ref
	ref.Path = "../skills/tools"
	if _, err := c.Resolve(t.Context(), ref, LibraryQuery{}); err == nil {
		t.Fatal("unlisted path resolved")
	}
	if _, err := c.List(t.Context(), LibraryQuery{CWD: "."}); err == nil {
		t.Fatal("relative cwd accepted")
	}
}

func TestLibraryGitRootSkill(t *testing.T) {
	c := New(t.TempDir(), []string{})
	git := stores.Store{ID: "git", Name: "repo", Kind: stores.KindGit}
	if err := c.Registry.Save([]stores.Store{git}); err != nil {
		t.Fatal(err)
	}
	root := c.Registry.Root(git)
	put(t, root, "SKILL.md", "---\nname: review\ndescription: Check changes\n---\n")
	put(t, root, "docs/usage.md", "instructions")
	put(t, root, ".git/config", "private metadata")
	if err := os.Symlink("/outside", filepath.Join(root, ".git", "link")); err != nil {
		t.Fatal(err)
	}
	q := LibraryQuery{SourceID: git.ID}
	page := list(t, c, q)
	if len(page.Entries) != 1 || page.Entries[0].Ref.Path != "." || page.Entries[0].Name != "review" {
		t.Fatal(page)
	}
	put(t, root, ".git/config", "changed")
	tree, err := c.Resolve(t.Context(), page.Entries[0].Ref, q)
	if err != nil || len(tree.Files) != 2 || tree.Files[0].RelativePath != "SKILL.md" || tree.Files[1].RelativePath != "docs/usage.md" {
		t.Fatal(err, tree.Entry)
	}
	put(t, root, "docs/.git/config", "private")
	if page := list(t, c, q); len(page.Entries) != 0 || len(page.Issues) != 1 {
		t.Fatal(page)
	}
	if err := os.Rename(filepath.Join(root, "docs"), filepath.Join(root, ".git", "docs")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, ".git"), filepath.Join(filepath.Dir(root), "hidden")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(root), "hidden"), filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	if page := list(t, c, q); len(page.Entries) != 0 || len(page.Issues) != 1 {
		t.Fatal(page)
	}
}

func TestLibraryPrivateNames(t *testing.T) {
	const token = "sk-abcdefghijkl"
	base, src, root := t.TempDir(), t.TempDir(), t.TempDir()
	c := New(base, []string{})
	c.LocalImages = func(context.Context) ([]imgstore.Entry, error) {
		return (imgstore.Store{Dir: filepath.Join(base, "images"), Shared: true}).List()
	}
	put(t, src, "Tariboyfile.yaml", "schema_version: 4\n")
	if _, err := buildDemo(base, src, token, "trial"); err != nil {
		t.Fatal(err)
	}
	put(t, root, "SKILL.md", "---\nname: "+token+"\ndescription: Check changes\n---\n")
	if err := c.Registry.Save([]stores.Store{
		{ID: "root", Name: "repo", Kind: stores.KindDir, Source: root},
		{ID: "oci", Name: "public", Kind: stores.KindRegistry, Source: "example.com/" + token + "/sample:trial"},
	}); err != nil {
		t.Fatal(err)
	}
	page := list(t, c, LibraryQuery{})
	raw, err := json.Marshal(page)
	if err != nil || strings.Contains(string(raw), token) {
		t.Fatal("private resource name in response", err)
	}
	if len(page.Entries) != 1 || page.Entries[0].Name != "demo:trial" || len(page.Issues) != 3 {
		t.Fatal(page)
	}
}

func TestLibraryReviewMCP(t *testing.T) {
	base := t.TempDir()
	c := New(base, []string{})
	dir := filepath.Join(base, "library", "mcp", "tools")
	put(t, dir, "bin/tool", "#!/bin/sh\nexit 0")
	for _, args := range []string{`["--prefix","review"]`, `["--token","private"]`, `["MODE=private"]`, `["--prefix","review\nspoof"]`, `["--prefix","https://user:pass@example.com/"]`} {
		put(t, dir, "Tariboyfile.yaml", "schema_version: 5\nmcp:\n  - name: tools\n    dir: ./bin\n    command: ./tool\n    args: "+args+"\n")
		p := list(t, c, LibraryQuery{SourceID: "my", Kind: "mcp"})
		if args != `["--prefix","review"]` {
			if len(p.Entries) != 0 || len(p.Issues) != 1 {
				t.Errorf("unreviewable invocation listed: %+v", p)
			}
			continue
		}
		if len(p.Entries) != 1 {
			t.Fatal(p)
		}
		info, err := c.Inspect(t.Context(), p.Entries[0].Ref)
		raw, _ := json.Marshal(info)
		if err != nil || info.Entry.Command != "bin/tool" || !strings.Contains(string(raw), `"args":["--prefix","review"]`) {
			t.Error(string(raw), err)
		}
	}
}

func TestLibraryPrivateURI(t *testing.T) {
	for scenario, uri := range map[string]string{
		"host file":            "file:///home/alice/private/attachment",
		"database credentials": "postgresql://alice:private@example.org/db",
		"compound scheme":      "git+ssh://alice:private@example.org/repo",
	} {
		t.Run(scenario, func(t *testing.T) {
			base := t.TempDir()
			c := New(base, []string{})
			put(t, base, "library/skills/demo/SKILL.md", "---\nname: demo\ndescription: "+uri+"\n---\nSee "+uri)
			page := list(t, c, LibraryQuery{SourceID: "my", Kind: "skill"})
			if len(page.Entries) != 1 {
				t.Fatal(page)
			}
			if page.Entries[0].Description != "[redacted]" {
				t.Error("exposed private URI in skill description")
			}
			tree, err := c.Resolve(t.Context(), page.Entries[0].Ref, LibraryQuery{})
			if err != nil {
				t.Fatal(err)
			}
			d, err := ImageDraft("role", "", "", nil, []Tree{tree})
			if err != nil || len(d.Files) != 1 {
				t.Error("exported private URI in skill", err)
			}
			if _, err := ImageDraft("role", "Read "+uri, "", nil, nil); err == nil {
				t.Error("exported private URI in instructions")
			}
			put(t, base, "library/mcp/tools/bin/tool", "#!/bin/sh\nexit 0")
			put(t, base, "library/mcp/tools/Tariboyfile.yaml", "schema_version: 5\nmcp:\n  - name: tools\n    dir: ./bin\n    command: ./tool\n    args: [\""+uri+"\"]\n")
			page = list(t, c, LibraryQuery{SourceID: "my", Kind: "mcp"})
			if len(page.Entries) != 0 || len(page.Issues) != 1 {
				t.Error("accepted private URI in MCP arguments")
			}
		})
	}
}

func TestNativePartial(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	c := New(t.TempDir(), []string{"HOME=" + home, "PATH=" + home})
	put(t, home, "codex", "#!/bin/sh\n")
	putSkill(t, home, ".codex/skills", "valid")
	put(t, home, ".codex/skills/broken/SKILL.md", "bad")
	put(t, cwd, ".agents/skills", "not a directory")
	q := LibraryQuery{CWD: cwd, Harness: "codex", Kind: "skill"}
	if page := list(t, c, q); len(page.Entries) != 1 || len(page.Issues) != 2 {
		t.Error(page)
	}
	if got, err := Native(t.Context(), c.env, q); err != nil || len(got) != 1 || got[0].Name != "valid" {
		t.Error(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Native(ctx, c.env, q); err != context.Canceled {
		t.Error(err)
	}
}

func buildDemo(base, src string, tags ...string) (build.Result, error) {
	return build.Build(build.Options{Tariboy: true, Store: imgstore.Store{Dir: filepath.Join(base, "images"), Shared: true}, SourceDir: src, Name: "demo", Tags: tags})
}

func TestPluginSkillsInComposer(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home, "PATH=" + home, "CODEX_HOME=" + home + "/codex-profile", "XDG_CACHE_HOME=" + home + "/cache"}
	c := New(t.TempDir(), env)
	put(t, home, "codex-profile/config.toml", "[plugins.\"disabled@test\"]\nenabled = false\n")
	cache := "codex-profile/plugins/cache/"
	putSkill(t, home, cache+"openai-curated-remote/superpowers/7.1.0/skills", "brainstorming")
	putSkill(t, home, cache+"openai-curated-remote/superpowers/6.0.0/skills", "obsolete")
	putSkill(t, home, cache+"test/disabled/1.0.0/skills", "disabled")
	put(t, home, ".config/opencode/opencode.jsonc", `{
		// Global plugins
		"plugins": ["superpowers@git+https://github.com/obra/superpowers.git",],
	}`)
	npm := "cache/opencode/npm/git-superpowers-0958a5557860/"
	putSkill(t, home, npm+"123/node_modules/superpowers/skills", "brainstorming")
	putSkill(t, home, npm+"123/node_modules/dependency/skills", "dependency")
	putSkill(t, home, npm+"122/node_modules/superpowers/skills", "obsolete")
	root := ".claude/plugins/cache/team/superpowers/7.0.2"
	put(t, home, ".claude/settings.json", `{"enabledPlugins":{"superpowers@team":true}}`)
	put(t, home, ".claude/plugins/installed_plugins.json", fmt.Sprintf(`{"version":2,"plugins":{"superpowers@team":[{"scope":"user","version":"7.0.2","installPath":%q}]}}`, filepath.Join(home, root)))
	putSkill(t, home, root+"/skills", "brainstorming")
	putSkill(t, home, ".claude/plugins/cache/team/superpowers/8.0.0/skills", "unregistered")
	for _, h := range []string{"codex", "opencode", "claude"} {
		put(t, home, h, "#!/bin/sh\nexit 1\n")
		q := LibraryQuery{Harness: h, Kind: "skill"}
		page := list(t, c, q)
		if len(page.Entries) != 1 || page.Entries[0].Name != "brainstorming" || !strings.HasPrefix(page.Entries[0].Ref.SourceID, "home:"+h+":") {
			t.Errorf("%s suggestions: %+v", h, page)
			continue
		}
		native, err := Native(t.Context(), env, q)
		if err != nil || len(native) != 1 || native[0].Ref != page.Entries[0].Ref {
			t.Fatal(native, err)
		}
		q.Query = "superpowers"
		if len(list(t, c, q).Entries) != 1 {
			t.Error("missing plugin source", h)
		}
	}
}

func TestConfiguredPluginSkills(t *testing.T) {
	home := t.TempDir()
	c := New(t.TempDir(), []string{"HOME=" + home, "PATH=" + home})
	put(t, home, "codex", "#!/bin/sh\n")
	put(t, home, ".codex/config.toml", "[plugins.\"tools@team\"]\nenabled = true\n[plugins.\"disabled@openai-curated-remote\"]\nenabled = false\n")
	putSkill(t, home, ".codex/plugins/cache/team/tools/1.10.0/skills", "review")
	putSkill(t, home, ".codex/plugins/cache/team/tools/1.9.0/skills", "old")
	putSkill(t, home, ".codex/plugins/cache/openai-curated-remote/disabled/1.0.0/skills", "hidden")
	put(t, home, "opencode", "#!/bin/sh\n")
	put(t, home, ".config/opencode/opencode.json", `{"plugin":[["@team/tools@latest",{}]]}`)
	putSkill(t, home, ".cache/opencode/packages/@team/tools@latest/node_modules/@team/tools/skills", "review")
	for _, h := range []string{"codex", "opencode"} {
		page := list(t, c, LibraryQuery{Harness: h, Kind: "skill"})
		if len(page.Entries) != 1 || page.Entries[0].Name != "review" {
			t.Errorf("%s suggestions: %+v", h, page)
		}
	}
}

func TestNativeMCPInventory(t *testing.T) {
	home := t.TempDir()
	put(t, home, "codex", "#!/bin/sh\nexit 1\n")
	put(t, home, ".codex/config.toml", `
[mcp_servers.docs]
command = "private-command"
args = ["secret-value"]
[mcp_servers.off]
url = "https://private.example.com/"
enabled = false
`)
	env := []string{"HOME=" + home, "PATH=" + home}
	c := New(t.TempDir(), env)
	q := LibraryQuery{Harness: "codex", Kind: "mcp"}
	page := list(t, c, q)
	raw, _ := json.Marshal(page)
	if len(page.Entries) != 2 || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "secret-value") {
		t.Fatal(string(raw))
	}
	native, err := Native(t.Context(), env, q)
	if err != nil || len(native) != 2 {
		t.Fatal(native, err)
	}
	for i, entry := range page.Entries {
		if entry != native[i] || entry.Writable || entry.Command != "" || !strings.HasPrefix(entry.Ref.SourceID, "native:") {
			t.Fatal(entry)
		}
		if _, err := c.Resolve(t.Context(), entry.Ref, q); err == nil {
			t.Fatal("native declaration resolved as executable")
		}
	}
	q.Query = "off"
	if matches := list(t, c, q).Entries; len(matches) != 1 || matches[0].Status != "disabled" {
		t.Fatal(matches)
	}
	q.Harness = "stub"
	if len(list(t, c, q).Entries) != 0 {
		t.Fatal("cross-harness leak")
	}
}

func TestClaudeSyncInOpenCode(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home, "PATH=" + home}
	c := New(t.TempDir(), env)
	for _, h := range []string{"opencode", "claude", "codex"} {
		put(t, home, h, "#!/bin/sh\nexit 1\n")
	}
	const syncDir = ".claude/skills/synced/"
	const account = "private-account"
	put(t, home, syncDir+".bucket-"+account, "")
	put(t, home, syncDir+account+"/manifest.json", `{"skills":[{"name":"deep-research"}]}`)
	putSkill(t, home, syncDir+account, "deep-research")
	putSkill(t, home, syncDir+account, "stale")
	putSkill(t, home, syncDir+"old", "other")
	putSkill(t, home, ".claude/skills/.trash", "deleted")
	q := LibraryQuery{Harness: "opencode", Kind: "skill"}
	page := list(t, c, q)
	if len(page.Entries) != 1 || page.Entries[0].Name != "deep-research" || page.Entries[0].Writable {
		t.Fatal(page)
	}
	ref := page.Entries[0].Ref
	data, _ := json.Marshal(page)
	if strings.Contains(string(data), account) || !strings.Contains(string(data), "Claude.ai Sync") {
		t.Fatal(string(data))
	}
	if tree, err := c.Resolve(t.Context(), ref, q); err != nil || tree.Entry.Ref != ref {
		t.Fatal(err)
	}
	native, err := Native(t.Context(), env, q)
	if err != nil || len(native) != 1 || native[0].Ref != ref {
		t.Fatal(native, err)
	}
	for _, h := range []string{"claude", "codex"} {
		if len(list(t, c, LibraryQuery{Harness: h, Kind: "skill"}).Entries) != 0 {
			t.Fatal(h)
		}
	}
	marker := filepath.Join(home, syncDir+".bucket-old")
	put(t, home, syncDir+".bucket-old", "")
	if len(list(t, c, q).Entries) != 0 {
		t.Fatal("ambiguous account caches")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	put(t, home, syncDir+account+"/manifest.json", `{"skills":[]}`)
	if _, err := c.Resolve(t.Context(), ref, q); err == nil {
		t.Fatal("removed skill resolved")
	}
}

func TestNestedSkills(t *testing.T) {
	home, cwd, base := t.TempDir(), t.TempDir(), t.TempDir()
	c := New(base, []string{"HOME=" + home, "PATH=" + home})
	for _, h := range []string{"codex", "opencode"} {
		put(t, home, h, "exit 1")
	}
	const root = ".agents/skills/"
	putSkill(t, home, root+"a/b/c/d/e", "six")
	putSkill(t, home, root+"a/b/c/d/e/f", "seven")
	putSkill(t, home, root+"a/.hidden", "hidden")
	putSkill(t, home, root+"node_modules", "package")
	putSkill(t, home, root, "parent")
	putSkill(t, home, root+"parent", "child")
	putSkill(t, cwd, root+"team", "project")
	putSkill(t, base, "library/skills/team", "local")
	putSkill(t, home, "outside", "escape")
	if err := os.Symlink(filepath.Join(home, "outside"), filepath.Join(home, root, "a/link")); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"codex", "opencode"} {
		q := LibraryQuery{Harness: h, CWD: cwd, Kind: "skill"}
		want := map[string]string{"project": root + "team/project", "local": "skills/team/local", "parent": "skills/parent", "six": "skills/a/b/c/d/e/six"}
		if h == "codex" {
			want["child"] = "skills/parent/child"
		}
		for _, e := range list(t, c, q).Entries {
			if e.Ref.Path != want[e.Name] {
				t.Fatal(h, e)
			}
			if _, err := c.Resolve(t.Context(), e.Ref, q); err != nil {
				t.Fatal(err)
			}
			delete(want, e.Name)
		}
		if len(want) != 0 {
			t.Fatal(h, want)
		}
	}
}

func TestSpecialSkillSources(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home, "PATH=" + home, "CODEX_HOME=" + home + "/profile", "XDG_CACHE_HOME=" + home + "/cache"}
	c := New(t.TempDir(), env)
	put(t, home, "codex", "exit 1")
	put(t, home, "opencode", "exit 1")
	putSkill(t, home, "profile/skills/.system", "builtin")
	const cache = "cache/opencode/skills/"
	putSkill(t, home, cache+"a9d7bf1648d15de94d9d9a397e66d38619833d06", "remote")
	putSkill(t, home, cache+"old", "stale")
	const config = ".config/opencode/opencode.jsonc"
	for _, cfg := range []string{`{"skills":["https://example.org/team"]}`, `{"skills":{"urls":["https://example.org/team/"]}}`} {
		put(t, home, config, cfg)
		for h, label := range map[string]string{"codex": "Codex System", "opencode": "OpenCode Remote Skills"} {
			q := LibraryQuery{Harness: h, Kind: "skill"}
			page := list(t, c, q)
			data, _ := json.Marshal(page)
			name := map[string]string{"codex": "builtin", "opencode": "remote"}[h]
			if len(page.Entries) != 1 || page.Entries[0].Ref.Path != name || page.Entries[0].Writable || !strings.Contains(string(data), label) || strings.Contains(string(data), "example.org") {
				t.Fatal(string(data))
			}
			native, err := Native(t.Context(), env, q)
			if err != nil || len(native) != 1 || native[0].Ref != page.Entries[0].Ref {
				t.Fatal(native, err)
			}
		}
	}
	put(t, home, config, "{}")
	if len(list(t, c, LibraryQuery{Harness: "opencode"}).Entries) != 0 {
		t.Fatal("disabled remote cache")
	}
}
