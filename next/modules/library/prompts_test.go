package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/resourcekit/catalog"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func promptRPC(t *testing.T, s *server) func(string, any, any) error {
	t.Helper()
	var reg rpckit.Registry
	if _, err := s.register(&reg); err != nil {
		t.Fatal(err)
	}
	return func(method string, p, out any) error {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return reg.Call(t.Context(), "prompt."+method, moduleproto.Invocation{Caller: moduleproto.Caller{Kind: "operator", Name: "local"}, Params: raw}, out)
	}
}

func TestPromptLifecycle(t *testing.T) {
	root := t.TempDir()
	s := newServer(root)
	call := promptRPC(t, s)
	dir := filepath.Join(root, "sources", "team", "prompts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw := "---\nname: review\ndescription: Check changes\n---\nFirst\r\n$skill\n"
	for _, name := range []string{"review", "wrong"} {
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	src, err := s.AddSource(t.Context(), library.SourceInput{Kind: "dir", Name: "team", Address: filepath.Dir(dir), Writable: true})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.List(t.Context(), library.LibraryQuery{Query: "CHANGES"})
	if err != nil || len(page.Issues) != 1 || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	remote := page.Entries[0]
	if remote.Ref.SourceID != src.ID || remote.Writable || remote.Ref.Kind != "prompt" || remote.Ref.Path != "prompts/review.md" {
		t.Fatal(remote)
	}
	var local library.LibraryEntry
	copyArgs := map[string]any{"ref": remote.Ref}
	if err = call("copy", copyArgs, &local); err != nil || !local.Writable || local.Ref.SourceID != "my" {
		t.Fatal(local, err)
	}
	if err := call("copy", copyArgs, nil); err == nil || err.Error() != "local prompt already exists" {
		t.Fatal("missing copy conflict", err)
	}
	page, err = s.List(t.Context(), library.LibraryQuery{Kind: "prompt"})
	if err != nil || len(page.Entries) != 2 {
		t.Fatal(page, err)
	}
	var updated library.LibraryEntry
	edit := map[string]any{"ref": remote.Ref, "body": "Updated"}
	if call("edit", edit, nil) == nil || call("delete", copyArgs, nil) == nil {
		t.Fatal("external prompt changed")
	}
	edit["ref"] = local.Ref
	if err = call("edit", edit, &updated); err != nil || updated.Ref.Revision == local.Ref.Revision {
		t.Fatal(err)
	}
	old := map[string]any{"ref": local.Ref}
	if call("show", old, nil) == nil || call("edit", edit, nil) == nil || call("delete", old, nil) == nil {
		t.Fatal("stale revision accepted")
	}
	if err = call("delete", map[string]any{"ref": updated.Ref}, nil); err != nil {
		t.Fatal(err)
	}
	var result struct{ Body string }
	if err = call("show", copyArgs, &result); err != nil || result.Body != "First\r\n$skill\n" {
		t.Fatal(result, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "review.md")); err != nil || string(data) != raw {
		t.Fatal("original changed")
	}
}

func TestPromptBoundaries(t *testing.T) {
	root := t.TempDir()
	s := newServer(root)
	call := promptRPC(t, s)
	var entry library.LibraryEntry
	create := func(name string) error {
		return call("create", map[string]string{"name": name, "body": "Review\n"}, &entry)
	}
	if create("../outside") == nil || create("one") != nil || create("one") == nil {
		t.Fatal("create validation")
	}
	ref := entry.Ref
	if err := create("two"); err != nil {
		t.Fatal(err)
	}
	if err := call("show", map[string]any{"ref": ref}, nil); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "library", "prompts")
	if err := os.Rename(dir, dir+"-outside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"-outside", dir); err != nil {
		t.Fatal(err)
	}
	if create("three") == nil || call("show", map[string]any{"ref": ref}, nil) == nil || call("delete", map[string]any{"ref": ref}, nil) == nil {
		t.Fatal("followed symlink")
	}
}

func TestPromptFileLinkAndEmptyEdit(t *testing.T) {
	root := t.TempDir()
	call := promptRPC(t, newServer(root))
	var item library.LibraryEntry
	if err := call("create", map[string]string{"name": "draft", "body": "Keep."}, &item); err != nil {
		t.Fatal(err)
	}
	if err := call("edit", map[string]any{"ref": item.Ref, "body": ""}, nil); err == nil {
		t.Fatal("empty edit accepted")
	}
	path := filepath.Join(root, "library", item.Ref.Path)
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("draft.md.original", path); err != nil {
		t.Fatal(err)
	}
	if err := call("show", map[string]any{"ref": item.Ref}, nil); err == nil {
		t.Fatal("followed file link")
	}
}

func TestExternalPromptPolicy(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	t.Setenv("TARIBOY_MODULE_DATA_DIR", data)
	schema := "assets/config/schema.json"
	config := filepath.Join(root, "package", schema)
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s := newServer(data)
	if err := s.loadConfig(); err != nil || s.AllowExternalDirectories {
		t.Fatal("default restriction", err)
	}
	if err := os.WriteFile(filepath.Join(data, "config.yaml"), []byte("sources:\n  restrict_directory: false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.loadConfig(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "prompts"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompts", "example.md"), []byte("---\nname: example\n---\nHello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := s.AddSource(t.Context(), library.SourceInput{Kind: "dir", Name: "external", Address: dir})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.List(t.Context(), library.LibraryQuery{SourceID: src.ID, Kind: "prompt"})
	if err != nil || !page.AllowExternalDirectories || len(page.Entries) != 1 {
		t.Fatal(page, err)
	}
	ref := promptRef{page.Entries[0].Ref}
	if _, err := s.showPrompt(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir+"-old", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.showPrompt(t.Context(), ref); err == nil {
		t.Fatal("followed replaced source")
	}
}
