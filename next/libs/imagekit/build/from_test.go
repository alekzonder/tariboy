package build

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/imagekit/imgstore"
	"github.com/google/go-containerregistry/pkg/registry"
)

func TestV4FromChain(t *testing.T) {
	base := source(t, "schema_version: 4\ncapabilities: [{name: mail}]\nskills: [{dir: ./skills/alpha}, {dir: ./skills/beta}]\nprompts: [{file: ./prompt.md}, {runtime: goal}]\n")
	write(t, filepath.Join(base, "skills/alpha/obsolete"), "old")
	write(t, filepath.Join(base, "ROLE.md"), "parent")
	child := source(t, "")
	manifest := filepath.Join(child, "Tariboyfile.yaml")
	o := opts(child, imgstore.Store{Dir: t.TempDir()})
	o.Tariboy = true
	buildChild := func(from string) string {
		write(t, manifest, "schema_version: 4\nfrom: "+from+"\ncapabilities: [{name: mail}, {name: goal}]\nskills: [{dir: ./skills/alpha}]\nprompts: [{runtime: goal}, {file: ./prompt.md}, {file: ./extra.md}]\n")
		r, err := Build(o)
		if err != nil {
			t.Fatal(err)
		}
		img, err := o.Store.Open(imgstore.Ref{Name: r.Name, Tag: "latest"})
		if err != nil || len(img.Manifest.Capabilities) != 2 || len(img.Manifest.Skills) != 2 || img.Manifest.Role == nil || img.Manifest.Role.Text != "parent" || len(img.Template.Entries) != 3 || img.Template.Entries[1].Runtime != "goal" {
			t.Fatalf("bad inheritance %+v %+v %v", img.Manifest, img.Template, err)
		}
		for _, m := range img.Members {
			if m.Name == "skills/alpha/obsolete" {
				t.Fatal("obsolete file inherited")
			}
		}
		return r.Digest
	}
	write(t, filepath.Join(child, "extra.md"), "new")
	d := buildChild(base)
	if entries, err := o.Store.List(); err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	parent := o
	parent.SourceDir, parent.Name, parent.Tags = base, "base", []string{"dev"}
	if _, err := Build(parent); err != nil {
		t.Fatal(err)
	}
	if d != buildChild("base:dev") {
		t.Fatal("parent ref changed digest")
	}
	write(t, manifest, "schema_version: 4\nfrom: ./\n")
	if _, err := Build(o); err == nil {
		t.Fatal("accepted cycle")
	}
}

func TestNoCache(t *testing.T) {
	o := opts(source(t, basic), imgstore.Store{Dir: t.TempDir()})
	r, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	o.NoCache = true
	assembled := false
	o.Progress = func(p Progress) { assembled = assembled || p.Stage == "Assembling image" }
	if got, err := Build(o); err != nil || !assembled || !got.Built || got.Digest != r.Digest {
		t.Fatal(got, err)
	}
}

// A source change after the fast check must not associate the old fingerprint with new bytes.
func TestFingerprintMatchesPublishedBytes(t *testing.T) {
	dir := source(t, basic)
	o := opts(dir, imgstore.Store{Dir: t.TempDir()})
	o.Progress = func(p Progress) {
		if p.Stage == "Assembling image" {
			write(t, filepath.Join(dir, "prompt.md"), "changed")
		}
	}
	first, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "prompt.md"), "prompt text\n")
	second := mustBuild(t, dir, o.Store)
	if first.Digest == second.Digest {
		t.Fatal("cached image contains changed prompt")
	}
}

func TestFromRegistry(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)
	ref := strings.TrimPrefix(srv.URL, "http://") + "/team/base:release"
	publisher := imgstore.Store{Dir: t.TempDir()}
	parent := opts(source(t, "schema_version: 4\ncapabilities: [{name: mail}]\nprompts: [{runtime: goal}]\n"), publisher)
	parent.Tariboy = true
	if _, err := Build(parent); err != nil {
		t.Fatal(err)
	}
	if _, err := publisher.Push(t.Context(), "demo", ref); err != nil {
		t.Fatal(err)
	}
	child := opts(source(t, "schema_version: 4\nfrom: "+ref+"\n"), imgstore.Store{Dir: t.TempDir()})
	if _, err := Build(child); err == nil {
		t.Fatal("standalone pulled missing parent")
	}
	child.Tariboy = true
	first, err := Build(child)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	child.NoCache = true
	second, err := Build(child)
	if err != nil || first.Digest != second.Digest {
		t.Fatal(second, err)
	}
	child.Tariboy = false
	if _, err := Build(child); err != nil {
		t.Fatal(err)
	}
	img, err := child.Store.OpenReference("demo")
	if err != nil || len(img.Manifest.Capabilities) != 1 || len(img.Template.Entries) != 1 || img.Template.Entries[0].Runtime != "goal" {
		t.Fatal(img.Manifest, img.Template, err)
	}
}

func TestBuildRepairsMissingLayer(t *testing.T) {
	o := opts(source(t, basic), imgstore.Store{Dir: t.TempDir()})
	first, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := filepath.Glob(filepath.Join(o.Store.Dir, "cache", "gzip-v1", "*"))
	if err != nil || len(keys) == 0 {
		t.Fatal(keys, err)
	}
	layer, err := os.ReadFile(keys[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(o.Store.Dir, "blobs", "sha256", string(layer))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	got, err := Build(o)
	if err != nil || !got.Built || got.Digest != first.Digest {
		t.Fatalf("missing layer not rebuilt: %+v %v", got, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
