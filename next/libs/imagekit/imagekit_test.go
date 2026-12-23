package imagekit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
)

func TestRestoreAndPackageLocalSkill(t *testing.T) {
	root, dest := t.TempDir(), t.TempDir()
	source := filepath.Join(root, "review")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	md := []byte("---\nname: review\ndescription: Check code\n---\n")
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), md, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "run"), []byte("check"), 0700); err != nil {
		t.Fatal(err)
	}
	hash, err := SkillHash(source)
	if err != nil {
		t.Fatal(err)
	}
	restore := NewSkills(t.TempDir())
	var out bytes.Buffer
	if err := restore.Restore(t.Context(), root, root, dest, &out); err != nil || out.Len() != 0 {
		t.Fatal(out.String(), err)
	}
	lock := fmt.Sprintf(`{"version":1,"skills":{"review":{"source":"./review","sourceType":"local","computedHash":%q}}}`, hash)
	if err := os.WriteFile(filepath.Join(root, "skills-lock.json"), []byte(lock), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := restore.Restore(ctx, root, root, dest, &out); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := restore.Restore(t.Context(), root, root, dest, &out); err != nil || strings.Contains(out.String(), "differs") {
		t.Fatal(out.String(), err)
	}
	dir := filepath.Join(dest, ".agents", "skills", "review")
	file := filepath.Join(dir, "SKILL.md")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	body, opened, err := ReadSkillFile(file, info)
	if err != nil || !os.SameFile(info, opened) || !bytes.Equal(body, md) {
		t.Fatal(string(body), err)
	}
	name, desc, err := SkillMeta(body)
	if err != nil || name != "review" || desc != "Check code" || !ValidSkillName(name) || ValidSkillName("../review") {
		t.Fatal(name, desc, err)
	}
	s, err := PrepareSkill(dir, "", "./review", "source", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateSkill(s); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSkills([]PreparedSkill{s, s}); err == nil {
		t.Fatal("duplicate skill accepted")
	}
	if tree, err := SkillTreeHash(s.Files); err != nil || tree != s.Metadata.TreeSHA256 {
		t.Fatal(tree, err)
	}
	entries := []TemplateEntry{}
	templateHash, err := TemplateHash(entries)
	if err != nil {
		t.Fatal(err)
	}
	img, err := Assemble(Manifest{SchemaVersion: 2, PromptTemplateSHA256: templateHash}, Template{SchemaVersion: 2, Entries: entries, SHA256: templateHash}, nil, []PreparedSkill{s})
	if err != nil {
		t.Fatal(err)
	}
	got, err := archive.Validate(img.Members)
	if err != nil {
		t.Fatal(err)
	}
	meta, files, ok := got.Skill(name)
	if !ok || meta != s.Metadata || len(files) != 2 || files[1].Name != "run" || files[1].Mode != 0700 || string(files[1].Body) != "check" {
		t.Fatal(meta, files)
	}
	if err := os.WriteFile(filepath.Join(source, "run"), []byte("edited"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := restore.Restore(t.Context(), root, root, dest, &out); err != nil || !strings.Contains(out.String(), "differs") {
		t.Fatal(out.String(), err)
	}
	if changed, err := os.ReadFile(filepath.Join(dir, "run")); err != nil || string(changed) != "edited" {
		t.Fatal(string(changed), err)
	}
}

func TestStoreAndBuildSource(t *testing.T) {
	work, source := t.TempDir(), t.TempDir()
	registry := StoreRegistry(work)
	store, err := registry.Add(t.Context(), "local", source, "")
	if err != nil || store.Kind != StoreDir {
		t.Fatal(store, err)
	}
	if got, err := StoreRegistry(work).Get("local"); err != nil || got != store {
		t.Fatal(got, err)
	}
	if !IsArchiveURL("https://example.test/role.tgz") || IsArchiveURL("http://example.test/role.tgz") {
		t.Fatal("unexpected archive URL policy")
	}
	dir := filepath.Join(work, "images")
	all, err := LockImages(dir)
	if err != nil {
		t.Fatal(err)
	}
	all()
	one, err := LockImage(dir, "demo")
	if err != nil {
		t.Fatal(err)
	}
	one()
	s := imgstore.Store{Dir: dir}
	if err := s.SetFingerprint("demo", "fp", "d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSourceDir("demo", source, "d1"); err != nil {
		t.Fatal(err)
	}
	if BuildSource(dir, "demo", "d1") != source || BuildSource(dir, "demo", "d2") != "" {
		t.Fatal("build source did not follow digest")
	}
}
