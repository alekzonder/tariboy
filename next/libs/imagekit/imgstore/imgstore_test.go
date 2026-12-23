package imgstore

import (
	"bytes"
	"context"
	"errors"

	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/flock"
)

func image(t *testing.T, body string) archive.Image {
	t.Helper()
	prompts := []archive.PromptLayer{{Source: "./p.md", Category: "source", Base: "p.md", Body: []byte(body)}}
	img, err := archive.Assemble("demo", time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC), nil, prompts, nil)
	if err != nil {
		t.Fatal(err)
	}
	d, err := (Store{Dir: t.TempDir()}).assemble(context.Background(), img, "", false)
	if err != nil {
		t.Fatal(err)
	}
	img.Manifest.Digest = d
	return img
}

func TestParseRef(t *testing.T) {
	for in, want := range map[string]Ref{
		"demo":         {"demo", "latest"},
		"demo:0.3.0":   {"demo", "0.3.0"},
		"my.image:dev": {"my.image", "dev"},
	} {
		got, err := ParseRef(in)
		if err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"My Image", "a/../b", "", "x:", "..", "a:b/c", ":tag", "a:-bad"} {
		if _, err := ParseRef(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestPublishResolveAndMove(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	one := image(t, "one")
	moved, err := s.Publish("demo", one, []string{"1.0.0", "latest"})
	if err != nil || len(moved) != 0 {
		t.Fatalf("moved %v err %v", moved, err)
	}
	for _, ref := range []string{"demo", "demo:latest", "demo:1.0.0"} {
		r, _ := ParseRef(ref)
		digest, path, err := s.Resolve(r)
		if err != nil || digest != one.Manifest.Digest || filepath.Base(path) != digest+".ref" {
			t.Fatalf("%s: %q %q %v", ref, digest, path, err)
		}
	}
	if _, err := s.Open(Ref{"demo", "latest"}); err != nil {
		t.Fatal(err)
	}
	two := image(t, "two")
	moved, err = s.Publish("demo", two, []string{"1.0.0", "latest"})
	if err != nil || len(moved) != 2 {
		t.Fatalf("moved %v err %v", moved, err)
	}
	if _, err := os.Stat(s.refPath("demo", one.Manifest.Digest)); err != nil {
		t.Fatalf("old ref gone: %v", err)
	}
	moved, _ = s.Publish("demo", two, []string{"latest"})
	if len(moved) != 0 {
		t.Fatalf("same content moved %v", moved)
	}
}

func TestRemoveKeepsTaggedRef(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	img := image(t, "one")
	if _, err := s.Publish("demo", img, []string{"1.0.0", "latest"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(Ref{"demo", "latest"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Resolve(Ref{"demo", "1.0.0"}); err != nil {
		t.Fatalf("still tagged ref lost: %v", err)
	}
	if err := s.Remove(Ref{"demo", "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.nameDir("demo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("name dir left: %v", err)
	}
	if err := s.Remove(Ref{"demo", "1.0.0"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if entries, _ := s.List(); len(entries) != 0 {
		t.Fatalf("%v", entries)
	}
}

func TestFingerprintRoundTrip(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, _, ok := s.Fingerprint("demo"); ok {
		t.Fatal("unexpected record")
	}
	if err := s.SetFingerprint("demo", "fp", "dg"); err != nil {
		t.Fatal(err)
	}
	if fp, dg, ok := s.Fingerprint("demo"); !ok || fp != "fp" || dg != "dg" {
		t.Fatalf("%q %q %v", fp, dg, ok)
	}
	if err := s.SetFingerprint("../x", "a", "b"); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestSourceDirIsKeptAcrossFingerprintUpdates(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, ok := s.SourceDir("demo"); ok {
		t.Fatal("source dir of an unbuilt image")
	}
	if err := s.SetSourceDir("demo", "/a", "d1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.SourceDir("demo"); ok {
		t.Fatal("source dir recorded without a fingerprint")
	}
	if err := s.SetFingerprint("demo", "fp1", "d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSourceDir("demo", "/a", "d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFingerprint("demo", "fp2", "d2"); err != nil {
		t.Fatal(err)
	}
	if dir, ok := s.SourceDir("demo"); !ok || dir != "/a" {
		t.Fatalf("source dir %q %v", dir, ok)
	}
	if fp, d, ok := s.Fingerprint("demo"); !ok || fp != "fp2" || d != "d2" {
		t.Fatalf("fingerprint %q %q %v", fp, d, ok)
	}
}

func TestCheckNameAndTagRejectLeadingPunctuation(t *testing.T) {
	for _, name := range []string{".demo", "-demo", "_demo", ".", ".."} {
		if CheckName(name) == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	for _, name := range []string{"demo", "0demo", "my.image", "a-b_c"} {
		if err := CheckName(name); err != nil {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for _, tag := range []string{".hidden", ".tmp-1", ".", ".."} {
		if CheckTag(tag) == nil {
			t.Errorf("tag %q accepted", tag)
		}
	}
	for _, tag := range []string{"latest", "1.0.0", "_x"} {
		if err := CheckTag(tag); err != nil {
			t.Errorf("tag %q: %v", tag, err)
		}
	}
}

func TestOpenRejectsArchiveOfOtherDigest(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	one, two := image(t, "one"), image(t, "two")
	if _, err := s.Publish("demo", one, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(s.SnapshotDir(one.Manifest.Digest), "manifest.json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.SnapshotDir(one.Manifest.Digest), "manifest.json"), two.Members[0].Body, 0400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(s.SnapshotDir(one.Manifest.Digest), "manifest.json"), 0400); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(Ref{"demo", "latest"}); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoveChecksNameAndTag(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, err := s.Publish("demo", image(t, "one"), []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []Ref{{"../demo", "latest"}, {"demo", "../tags/latest"}, {"demo", ".latest"}} {
		if err := s.Remove(ref); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%v: err = %v", ref, err)
		}
	}
	if _, _, err := s.Resolve(Ref{"demo", "latest"}); err != nil {
		t.Fatal(err)
	}
}

func TestListReadsOnlyTheManifest(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	img := image(t, "one")
	if _, err := s.Publish("demo", img, []string{"1.0.0", "latest"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(s.SnapshotDir(img.Manifest.Digest), "prompt/template.json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.SnapshotDir(img.Manifest.Digest), "prompt/template.json"), nil, 0400); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List()
	if err != nil || len(entries) != 2 || entries[1].Tag != "latest" || entries[1].Digest != img.Manifest.Digest || entries[1].BuiltAt == "" {
		t.Fatalf("%+v %v", entries, err)
	}
	if _, err := s.Open(Ref{"demo", "latest"}); err == nil {
		t.Fatal("broken archive opened")
	}
}

func TestPruneUntagged(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	one, two := image(t, "one"), image(t, "two")
	if _, err := s.Publish("demo", one, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish("demo", two, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish("other", one, []string{"old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish("other", two, []string{"old"}); err != nil {
		t.Fatal(err)
	}
	// A temporary file of an interrupted write is not an archive.
	if err := os.WriteFile(filepath.Join(s.refsDir("demo"), ".tmp-x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := s.PruneUntagged("demo")
	if err != nil || len(removed) != 1 || removed[0] != one.Manifest.Digest {
		t.Fatalf("removed %v err %v", removed, err)
	}
	if _, err := os.Stat(s.refPath("demo", one.Manifest.Digest)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untagged archive left: %v", err)
	}
	if _, err := s.Open(Ref{"demo", "latest"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.refPath("other", one.Manifest.Digest)); err != nil {
		t.Fatalf("other image pruned: %v", err)
	}
	if _, err := s.PruneUntagged("../demo"); err == nil {
		t.Fatal("bad name accepted")
	}
	all, err := s.PruneAllUntagged()
	if err != nil || len(all) != 1 || all[0] != (Pruned{Name: "other", Digest: one.Manifest.Digest}) {
		t.Fatalf("all %v err %v", all, err)
	}
	if again, err := s.PruneAllUntagged(); err != nil || len(again) != 0 {
		t.Fatalf("again %v err %v", again, err)
	}
	if _, err := os.Stat(filepath.Join(s.refsDir("demo"), ".tmp-x")); err != nil {
		t.Fatalf("temporary file touched: %v", err)
	}
}

// heldName takes the lock of name in s and returns its release.
func heldName(t *testing.T, s Store, name string) func() {
	t.Helper()
	unlock, err := flock.Image(s.Dir, name)
	if err != nil {
		t.Fatal(err)
	}
	return unlock
}

func TestStoreWritersWaitForTheNameLock(t *testing.T) {
	one, two := image(t, "one"), image(t, "two")
	var buf bytes.Buffer
	tmp := Store{Dir: t.TempDir()}
	if _, err := tmp.Publish("demo", two, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	if err := tmp.Export(Ref{"demo", "latest"}, &buf); err != nil {
		t.Fatal(err)
	}
	ops := map[string]func(Store) error{
		"publish": func(s Store) error { _, err := s.Publish("demo", two, []string{"latest"}); return err },
		"import": func(s Store) error {
			_, err := s.Import(bytes.NewReader(buf.Bytes()), true)
			return err
		},
		"remove": func(s Store) error { return s.Remove(Ref{"demo", "latest"}) },
		"prune":  func(s Store) error { _, err := s.PruneUntagged("demo"); return err },
	}
	for name, op := range ops {
		s := Store{Dir: t.TempDir()}
		if _, err := s.Publish("demo", one, []string{"latest"}); err != nil {
			t.Fatal(err)
		}
		unlock := heldName(t, s, "demo")
		done := make(chan error, 1)
		go func() { done <- op(s) }()
		select {
		case err := <-done:
			unlock()
			t.Fatalf("%s ran while the name was locked: %v", name, err)
		case <-time.After(150 * time.Millisecond):
		}
		unlock()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never ran", name)
		}
	}
}

func TestDaemonStoreProtectsPinnedImages(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	s := Store{Dir: filepath.Join(base, "images")}
	if err := os.WriteFile(filepath.Join(base, "core.db"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := image(t, "first")
	if _, err := s.Publish("bare", first, []string{"latest"}); err == nil {
		t.Fatal("published reserved image")
	}
	for _, img := range []archive.Image{first, image(t, "second")} {
		if _, err := s.Publish("demo", img, []string{"latest"}); err != nil {
			t.Fatal(err)
		}
	}
	if removed, err := s.PruneAllUntagged(); err != nil || len(removed) > 0 {
		t.Fatalf("clean: %v %v", removed, err)
	}
	if err := s.Remove(Ref{"demo", "latest"}); err == nil {
		t.Fatal("removed daemon tag")
	} else if strings.Contains(err.Error(), "tariboy image rm") {
		t.Fatalf("suggested unavailable command: %v", err)
	}
	if _, err := os.Stat(s.refPath("demo", first.Manifest.Digest)); err != nil {
		t.Fatal(err)
	}
}

func TestPublishDoesNotMoveEarlierTagOnFailure(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	old := image(t, "first")
	if _, err := s.Publish("demo", old, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(s.tagsDir("demo"), "blocked"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish("demo", image(t, "second"), []string{"latest", "blocked"}); err == nil {
		t.Fatal("published to directory")
	}
	if got, _, err := s.Resolve(Ref{"demo", "latest"}); err != nil || got != old.Manifest.Digest {
		t.Fatalf("latest changed: %s %v", got, err)
	}
}

func TestPublishRejectsRedirectedStore(t *testing.T) {
	t.Parallel()
	store := Store{Dir: filepath.Join(t.TempDir(), "images")}
	if err := os.Symlink(t.TempDir(), store.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish("demo", image(t, "test"), []string{"latest"}); err == nil {
		t.Fatal("published through a symlink")
	}
}

func TestBuildRecordIsSpecificToRepositoryAndDigest(t *testing.T) {
	ref, err := ParseExistingRef("localhost:5000/team/demo:dev")
	if err != nil || ref.Name != "localhost:5000/team/demo" || ref.Tag != "dev" {
		t.Fatal(ref, err)
	}
	s := Store{Dir: t.TempDir()}
	if err := s.SetFingerprint(ref.Name, "fp", "d1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSourceDir(ref.Name, "/src", "d1"); err != nil {
		t.Fatal(err)
	}
	if s.BuildSource(ref.Name, "d1") != "/src" || s.BuildSource(ref.Name, "d2") != "" {
		t.Fatal("stale source lookup")
	}
	if dir := filepath.Dir(s.StatCachePath(ref.Name)); filepath.Dir(dir) != filepath.Join(s.Dir, "names") {
		t.Fatal(dir)
	}
}

func TestPublishRollsBackTagsAndRefOnRecordFailure(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	one, two := image(t, "one"), image(t, "two")
	if _, err := s.Publish("demo", one, []string{"latest"}); err != nil {
		t.Fatal(err)
	}
	// Simulate failure of the last atomic rename, after both tags have moved.
	if err := os.Mkdir(filepath.Join(s.nameDir("demo"), sourceFile), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.PublishOCI(t.Context(), two, []string{"latest", "dev"}, "./src", "fp", "", false); err == nil {
		t.Fatal("overwrote a directory")
	}
	got, err := s.OpenReference("demo")
	if err != nil || got.Manifest.Digest != one.Manifest.Digest {
		t.Fatal(got.Manifest, err)
	}
	for _, ref := range []string{"demo:dev", "demo@sha256:" + two.Manifest.Digest} {
		if _, err := s.OpenReference(ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("left %s: %v", ref, err)
		}
	}
}
