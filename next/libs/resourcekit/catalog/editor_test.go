package library

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLibraryCopy(t *testing.T) {
	ctx := t.Context()
	c := New(t.TempDir(), nil)
	dir := filepath.Join(c.base.SourcesDir(), "sample")
	putSkill(t, dir, "skills", "review")
	put(t, dir, "skills/review/bin/tool", "test")
	source, err := c.AddSource(ctx, SourceInput{Kind: "dir", Name: "sample", Address: dir})
	if err != nil {
		t.Fatal(err)
	}
	input := SourceID{SourceID: source.ID}
	ref := list(t, c, LibraryQuery{SourceID: source.ID}).Entries[0].Ref
	before, err := os.ReadFile(filepath.Join(dir, "skills/review/SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	draft := ResourceDraft{SourceID: ref.SourceID, Kind: "skill", Name: "review", Path: ref.Path, ExpectedRevision: ref.Revision, Files: []ResourceFile{{Path: "SKILL.md", Content: string(before) + "New instructions"}}}
	if _, err := c.Save(ctx, draft); err == nil {
		t.Fatal("read-only write")
	}
	req := CopyRequest{Ref: ref, TargetID: "my", Name: "personal"}
	copy, err := c.Copy(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Copy(ctx, req); err == nil {
		t.Fatal("overwrote a copy")
	}
	if _, err := c.RemoveSource(ctx, input); err == nil {
		t.Fatal("removed without confirmation")
	}
	input.Confirmed = true
	if _, err := c.RemoveSource(ctx, input); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "skills/review/SKILL.md"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal(err, "changed original")
	}
	detail, err := c.Inspect(ctx, copy.Ref)
	if err != nil || detail.Origin == nil || *detail.Origin != ref || len(detail.Files) != 2 || detail.Files[1].Content != "test" || !detail.Files[1].Executable {
		t.Fatal(detail, err)
	}
	draft.SourceID, draft.Name, draft.Path, draft.ExpectedRevision = "my", "personal", copy.Ref.Path, copy.Ref.Revision
	draft.Files[0].Content = detail.Files[0].Content + "New instructions"
	updated, err := c.Save(ctx, draft)
	if err != nil || updated.Ref == copy.Ref {
		t.Fatal(updated, err)
	}
	if _, err := c.Save(ctx, draft); err == nil {
		t.Fatal("accepted stale revision")
	}
	if detail, err := c.Inspect(ctx, updated.Ref); err != nil || len(detail.Files) != 2 || detail.Origin == nil {
		t.Fatal(detail, err)
	}
}

func TestLibrarySourceGuards(t *testing.T) {
	c := New(t.TempDir(), nil)
	ctx := t.Context()
	secret := t.TempDir()
	if _, err := c.AddSource(ctx, SourceInput{Kind: "dir", Name: "a", Address: secret, Writable: true}); err == nil {
		t.Fatal("arbitrary directory")
	}
	if _, err := c.AddSource(ctx, SourceInput{Kind: "registry", Name: "a", Address: "example.org/team/image:v1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddSource(ctx, SourceInput{Kind: "registry", Name: "a", Address: "example.org/team/image:v2"}); err == nil {
		t.Fatal("duplicate source")
	}
	d := ResourceDraft{SourceID: "my", Kind: "skill", Name: "review", Files: []ResourceFile{{Path: "SKILL.md", Content: "---\nname: review\ndescription: Check changes\n---\n"}}}
	if err := os.MkdirAll(c.myStore().Source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(c.myStore().Source, "skills")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Save(ctx, d); err == nil {
		t.Fatal("followed symlink")
	}
	if files, err := os.ReadDir(secret); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestLibrarySourceManifests(t *testing.T) {
	c := New(t.TempDir(), nil)
	ctx := t.Context()
	draft := ResourceDraft{SourceID: "my", Name: "tools", Kind: "mcp", Files: []ResourceFile{{Path: "Tariboyfile.yaml", Content: "schema_version: 5\nmcp:\n  - name: tools\n    dir: ./bin\n    command: ./tool\n"}, {Path: "bin/tool", Content: "#!/bin/sh\ntouch " + filepath.Join(string(c.base), "started"), Executable: true}}}
	entry, err := c.Save(ctx, draft)
	if err != nil || entry.Command != "bin/tool" {
		t.Fatal(entry, err)
	}
	if _, err := os.Stat(filepath.Join(string(c.base), "started")); !os.IsNotExist(err) {
		t.Fatal("ran MCP")
	}
	draft.Kind = "image-source"
	draft.Files[0].Content += "    args: [--token, sk-abcdefghijkl]\n"
	if _, err := c.Save(ctx, draft); err == nil {
		t.Fatal("saved secret")
	}
	draft.Files[0].Content = "schema_version: 4\n"
	draft.Files[1].Path = ".git/config"
	if _, err := c.Save(ctx, draft); err == nil {
		t.Fatal("saved git metadata")
	}
	draft.Files = draft.Files[:1]
	if _, err := c.Save(ctx, draft); err != nil {
		t.Fatal(err)
	}
}

func TestLibrarySourceWritableDirectory(t *testing.T) {
	c := New(t.TempDir(), nil)
	ctx := t.Context()
	dir := filepath.Join(c.base.SourcesDir(), "team")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := c.AddSource(ctx, SourceInput{Kind: "dir", Name: "team", Address: dir, Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	d := ResourceDraft{SourceID: s.ID, Kind: "image-source", Name: "review", Files: []ResourceFile{{Path: "Tariboyfile.yaml", Content: "schema_version: 4\n"}}}
	if _, err = c.Save(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Save(ctx, d); err == nil {
		t.Fatal("wrote to replaced source")
	}
	hidden := filepath.Join(c.base.SourcesDir(), "store", ".git")
	if err = os.MkdirAll(hidden, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = c.AddSource(ctx, SourceInput{Kind: "dir", Name: "hidden", Address: hidden, Writable: true}); err == nil {
		t.Fatal("registered git metadata")
	}
}

func TestLibrarySourceImageFiles(t *testing.T) {
	c := New(t.TempDir(), nil)
	for _, manifest := range []string{"prompts:\n  - file: /etc/hosts", "skills:\n  - dir: ../../../home", "from: ../../../parent", "mcp:\n  - name: app\n    dir: bin\n    command: missing"} {
		d := ResourceDraft{SourceID: "my", Kind: "image-source", Name: "demo", Files: []ResourceFile{{Path: "Tariboyfile.yaml", Content: "schema_version: 5\n" + manifest + "\n"}}}
		if _, err := c.Save(t.Context(), d); err == nil {
			t.Fatalf("saved unsafe manifest %s", manifest)
		}
	}
}

func TestLibraryExternalDirectory(t *testing.T) {
	c := New(t.TempDir(), nil)
	dir := t.TempDir()
	ctx := t.Context()
	in := SourceInput{Kind: "dir", Name: "team", Address: dir, Writable: true}
	if _, err := c.AddSource(ctx, in); err == nil {
		t.Fatal("external directory accepted by default")
	}
	c.AllowExternalDirectories = true
	if err := os.Mkdir(filepath.Join(dir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"relative", dir + "/../" + filepath.Base(dir), dir + "/missing", dir + "/.git", link} {
		if _, err := c.AddSource(ctx, SourceInput{Kind: "dir", Name: "bad", Address: addr}); err == nil {
			t.Fatalf("unsafe directory %s", addr)
		}
	}
	src, err := c.AddSource(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	// Re-enabling the default does not revoke a registered source.
	c = New(string(c.base), nil)
	if _, err := c.AddSource(ctx, SourceInput{Kind: "dir", Name: "another", Address: t.TempDir()}); err == nil {
		t.Fatal("restriction not restored")
	}
	if _, err := c.Save(ctx, ResourceDraft{SourceID: src.ID, Kind: "image-source", Name: "demo", Files: []ResourceFile{{Path: "Tariboyfile.yaml", Content: "schema_version: 4\n"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RemoveSource(ctx, SourceID{SourceID: src.ID, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("removed external directory", err)
	}
}
