package build

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/alekzonder/tariboy/next/libs/imagekit/tfile"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skillBody(name, extra string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: Skill %s\n---\n%s\n", name, name, extra)
}

// source writes a small image source and returns its directory.
func source(t *testing.T, tfileBody string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo")
	write(t, filepath.Join(dir, "Tariboyfile.yaml"), tfileBody)
	write(t, filepath.Join(dir, "skills/alpha/SKILL.md"), skillBody("alpha", "one"))
	write(t, filepath.Join(dir, "skills/beta/SKILL.md"), skillBody("beta", "one"))
	write(t, filepath.Join(dir, "prompt.md"), "prompt text\n")
	age(t, dir)
	return dir
}

// age moves every mtime under dir an hour back so the stat cache trusts it.
func age(t *testing.T, dir string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(p, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
}

const basic = `schema_version: 4
skills:
  - dir: ./skills/alpha
  - dir: ./skills/beta
    only: tariboy
prompts:
  - file: ./prompt.md
`

func opts(dir string, store imgstore.Store) Options {
	return Options{SourceDir: dir, Store: store, Now: func() time.Time { return time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC) }}
}

func refFiles(t *testing.T, store imgstore.Store, name string) []string {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(store.Dir, "names", name, "refs"))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestBuildFirstAndUnchanged(t *testing.T) {
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	first, err := Build(opts(dir, store))
	if err != nil || !first.Built || first.Name != "demo" || !slices.Equal(first.Tags, []string{"latest"}) {
		t.Fatalf("%+v %v", first, err)
	}
	second, err := Build(opts(dir, store))
	if err != nil || second.Built || second.Digest != first.Digest {
		t.Fatalf("%+v %v", second, err)
	}
	if got := refFiles(t, store, "demo"); len(got) != 1 {
		t.Fatalf("refs %v", got)
	}
}

func TestBuildSkillEditMovesTags(t *testing.T) {
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	first, _ := Build(opts(dir, store))
	write(t, filepath.Join(dir, "skills/alpha/SKILL.md"), skillBody("alpha", "two"))
	second, err := Build(opts(dir, store))
	if err != nil || !second.Built || second.Digest == first.Digest {
		t.Fatalf("%+v %v", second, err)
	}
	slices.Sort(second.Moved)
	if !slices.Equal(second.Moved, []string{"latest"}) {
		t.Fatalf("moved %v", second.Moved)
	}
	if got := refFiles(t, store, "demo"); len(got) != 2 {
		t.Fatalf("refs %v", got)
	}
}

func TestBuildIgnoresTariboyOnlySkill(t *testing.T) {
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	if _, err := Build(opts(dir, store)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "skills/beta/SKILL.md"), skillBody("beta", "changed"))
	res, err := Build(opts(dir, store))
	if err != nil || res.Built {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestBuildTouchWithoutChange(t *testing.T) {
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	if _, err := Build(opts(dir, store)); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, p := range []string{"skills/alpha/SKILL.md", "prompt.md", "Tariboyfile.yaml"} {
		if err := os.Chtimes(filepath.Join(dir, p), now, now); err != nil {
			t.Fatal(err)
		}
	}
	res, err := Build(opts(dir, store))
	if err != nil || res.Built {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestBuildChangedPrompt(t *testing.T) {
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	if _, err := Build(opts(dir, store)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "prompt.md"), "changed\n")
	if res, _ := Build(opts(dir, store)); !res.Built {
		t.Fatal("prompt change not built")
	}
}

func TestBuildNewTagRebuildsPointers(t *testing.T) {
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	first, _ := Build(opts(dir, store))
	o := opts(dir, store)
	o.Tags = []string{"stable"}
	res, err := Build(o)
	if err != nil || !res.Built || res.Digest != first.Digest || len(res.Moved) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestBuildDropsCapabilities(t *testing.T) {
	dir := source(t, `schema_version: 4
capabilities:
  - name: some-capability
skills:
  - dir: ./skills/alpha
prompts:
  - file: ./prompt.md
`)
	store := imgstore.Store{Dir: t.TempDir()}
	res, err := Build(opts(dir, store))
	if err != nil || !res.Built {
		t.Fatalf("%+v %v", res, err)
	}
	img, err := store.Open(imgstore.Ref{Name: "demo", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(res.Warnings, capabilitiesWarning) {
		t.Fatalf("warnings %q", res.Warnings)
	}
	if len(img.Manifest.Capabilities) != 0 {
		t.Fatalf("capabilities %v", img.Manifest.Capabilities)
	}
	for _, e := range img.Template.Entries {
		if e.Kind != "file" {
			t.Fatalf("entry %+v", e)
		}
	}
}

func TestBuildRejectsBadNames(t *testing.T) {
	store := imgstore.Store{Dir: t.TempDir()}
	for _, name := range []string{"My Image", "Demo", "a//b", ".."} {
		dir := source(t, basic)
		o := opts(dir, store)
		o.Name = name
		if _, err := Build(o); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	// The rule allows lowercase letters, digits, dot, underscore, hyphen.
	o := opts(source(t, basic), store)
	o.Name = "registry.local:5000/org/my.image_1-x"
	if _, err := Build(o); err != nil {
		t.Errorf("valid name rejected: %v", err)
	}
	// A source directory named like "My Image" fails without --name.
	bad := filepath.Join(t.TempDir(), "My Image")
	write(t, filepath.Join(bad, "Tariboyfile.yaml"), "schema_version: 4\nskills: []\nprompts: []\n")
	if _, err := Build(opts(bad, store)); err == nil {
		t.Error("directory name My Image accepted")
	}
	o = opts(source(t, basic), store)
	o.Tags = []string{"Bad Tag"}
	if _, err := Build(o); err == nil {
		t.Error("bad tag accepted")
	}
}

func TestBuildImageReadsBack(t *testing.T) {
	dir := source(t, basic)
	write(t, filepath.Join(dir, "ROLE.md"), "a role\n")
	store := imgstore.Store{Dir: t.TempDir()}
	if _, err := Build(opts(dir, store)); err != nil {
		t.Fatal(err)
	}
	img, err := store.Open(imgstore.Ref{Name: "demo", Tag: "latest"})
	if err != nil || img.Manifest.Role == nil || len(img.Manifest.Skills) != 1 {
		t.Fatalf("%+v %v", img.Manifest, err)
	}
	var _ archive.Image = img
}

// trustFreshFiles lets the stat cache trust files changed just now: age()
// sets an old mtime, but the change time of every file is fresh.
func trustFreshFiles(t *testing.T) {
	prev := racyWindow
	racyWindow = 0
	t.Cleanup(func() { racyWindow = prev })
}

func TestBuildUnchangedIsFast(t *testing.T) {
	trustFreshFiles(t)
	dir := source(t, basic)
	for i := 0; i < 200; i++ {
		write(t, filepath.Join(dir, "skills/alpha/refs", fmt.Sprintf("f%03d.md", i)), fmt.Sprintf("file %d\n", i))
	}
	age(t, dir)
	store := imgstore.Store{Dir: t.TempDir()}
	if res, err := Build(opts(dir, store)); err != nil || !res.Built {
		t.Fatalf("%+v %v", res, err)
	}
	reads := 0
	hashHook = func(string) { reads++ }
	defer func() { hashHook = nil }()
	start := time.Now()
	res, err := Build(opts(dir, store))
	elapsed := time.Since(start)
	if err != nil || res.Built {
		t.Fatalf("%+v %v", res, err)
	}
	if reads != 0 {
		t.Fatalf("second build hashed %d file bodies", reads)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("unchanged build took %s", elapsed)
	}
	t.Logf("unchanged build of 200 skill files: %s", elapsed)
}

func TestFingerprintIsPathIndependent(t *testing.T) {
	a, b := source(t, basic), source(t, basic)
	fa, fb := fingerprintOf(t, a), fingerprintOf(t, b)
	if fa != fb {
		t.Fatalf("%s != %s", fa, fb)
	}
}

func fingerprintOf(t *testing.T, dir string) string {
	t.Helper()
	loaded, err := tfile.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := Fingerprint(loaded.ForStandalone())
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

func TestTariboyKeepsDaemonEntries(t *testing.T) {
	dir := source(t, `schema_version: 4
capabilities:
  - name: mail
prompts:
  - file: ./prompt.md
`)
	store := imgstore.Store{Dir: t.TempDir()}
	o := opts(dir, store)
	o.Tariboy = true
	if _, err := Build(o); err != nil {
		t.Fatal(err)
	}
	img, err := store.Open(imgstore.Ref{Name: "demo", Tag: "latest"})
	if err != nil {
		t.Fatal(err)
	}
	if len(img.Manifest.Capabilities) != 1 || img.Manifest.Capabilities[0].Name != "mail" || len(img.Template.Entries) != 1 {
		t.Fatalf("capabilities %+v, prompts %+v", img.Manifest.Capabilities, img.Template.Entries)
	}
}

func TestPublishRollsBackOnSourceRecordFailure(t *testing.T) {
	t.Parallel()
	dir := source(t, basic)
	store := imgstore.Store{Dir: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(store.Dir, "names", "demo", "source.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(opts(dir, store)); err == nil {
		t.Fatal("built with unwritable source metadata")
	}
	if got, err := store.List(); err != nil || len(got) > 0 {
		t.Fatalf("images after failure %+v %v", got, err)
	}
}

func TestLayeredExcludedPrompt(t *testing.T) {
	dir := source(t, basic)
	write(t, filepath.Join(dir, "../base", tfile.Filename), "schema_version: 4\nprompts:\n  - file: ./missing.md\n    only: tariboy\n")
	write(t, filepath.Join(dir, tfile.Filename), basic+"from: ../base\n")
	store := imgstore.Store{Dir: t.TempDir()}
	if _, err := Build(opts(dir, store)); err != nil {
		t.Fatal(err)
	}
	img, err := store.Open(imgstore.Ref{Name: "demo", Tag: "latest"})
	if err != nil || len(img.Template.Entries) != 1 || img.Template.Entries[0].Source != "./prompt.md" {
		t.Fatalf("%+v %v", img.Template, err)
	}
}

func TestOversizedRebuildKeepsPublishedImage(t *testing.T) {
	dir := source(t, "schema_version: 4\nprompts:\n  - file: ./prompt.md\n")
	store := imgstore.Store{Dir: t.TempDir(), Shared: true}
	first := mustBuild(t, dir, store)
	manifest := "schema_version: 4\nskills:\n"
	for _, name := range []string{"alpha", "beta", "gamma", "delta"} {
		manifest += "  - dir: ./skills/" + name + "\n"
		root := filepath.Join(dir, "skills", name)
		write(t, filepath.Join(root, "SKILL.md"), skillBody(name, "test"))
		for i := range 1023 {
			write(t, filepath.Join(root, fmt.Sprintf("file%d", i)), "x")
		}
	}
	write(t, filepath.Join(dir, tfile.Filename), manifest)
	if _, err := Build(opts(dir, store)); err == nil || !strings.Contains(privateCause(err), "too many files") {
		t.Errorf("expected archive member limit, got %v", err)
	}
	got, err := store.Open(imgstore.Ref{Name: first.Name, Tag: "latest"})
	if err != nil || got.Manifest.Digest != first.Digest {
		t.Errorf("latest = %q, %v", got.Manifest.Digest, err)
	}
	if _, digest, ok := store.Fingerprint(first.Name); !ok || digest != first.Digest {
		t.Errorf("changed build record to %q", digest)
	}
	if refs := refFiles(t, store, first.Name); len(refs) != 1 {
		t.Errorf("left invalid ref %v", refs)
	}
}

func TestStatCacheRequiresNativeFileIdentity(t *testing.T) {
	files := fstest.MapFS{"prompt.md": {Data: []byte("hello")}}
	info, err := files.Stat("prompt.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := statOf(info); ok {
		t.Fatal("trusted a file without inode and change time")
	}
}
