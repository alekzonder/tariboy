package module

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func TestAssetsDigest(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	src := t.TempDir()
	const manifest = `{"name":"sample","version":"1","protocol":1,"assets":{"ui":"assets/ui"}}`
	check(t, os.WriteFile(filepath.Join(src, "module.json"), []byte(manifest), 0600))
	check(t, os.MkdirAll(filepath.Join(src, "assets/ui/js"), 0700))
	const file = "assets/ui/js/index.js"
	code := filepath.Join(src, file)
	check(t, os.WriteFile(code, []byte("original"), 0600))
	m, before, err := h.PreviewDigest(ctx, src)
	check(t, err)
	install, err := h.PrepareInstall(ctx, src, m.Permissions, before)
	check(t, err)
	check(t, os.WriteFile(code, []byte("modified"), 0600))
	_, after, err := h.PreviewDigest(ctx, src)
	check(t, err)
	if before == after {
		t.Fatal("asset mutation missed")
	}
	if _, err = install(ctx); err == nil {
		t.Fatal("installed unapproved asset")
	}

	dir := filepath.Join(h.root, m.Name)
	pkg := filepath.Join(dir, "package")
	kept := filepath.Join(dir, "data", "state")
	check(t, os.MkdirAll(filepath.Dir(kept), 0700))
	check(t, os.WriteFile(kept, []byte("keep"), 0600))
	installed := filepath.Join(pkg, file)
	check(t, os.MkdirAll(filepath.Dir(installed), 0700))
	check(t, os.WriteFile(installed, []byte("partial"), 0600))
	link := installed + ".link"
	check(t, os.Symlink(kept, link))
	if _, err := h.Install(ctx, src, moduleproto.Permissions{}); err == nil {
		t.Fatal("removed unexpected symlink")
	}
	check(t, os.Remove(link))
	_, err = h.Install(ctx, src, m.Permissions)
	check(t, err)
	check(t, os.Rename(pkg, filepath.Join(h.root, ".removing-sample")))
	check(t, h.Enable(ctx, m.Name))
	check(t, h.Restart(ctx, m.Name))
	info, err := h.Inspect(ctx, m.Name)
	check(t, err)
	if info.Running || !info.Enabled {
		t.Fatal(info)
	}
	check(t, os.WriteFile(installed, []byte("changed"), 0600))
	if h.Restart(ctx, m.Name) == nil || h.Enable(ctx, m.Name) == nil {
		t.Fatal("accepted modified installed asset")
	}
	check(t, h.Uninstall(ctx, m.Name, false))
	if got, err := os.ReadFile(kept); err != nil || string(got) != "keep" {
		t.Fatal("lost retained data", err)
	}
}

func TestAssetsWithPrograms(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	src := programFixture(t, "sample")
	m, err := h.Preview(ctx, src)
	check(t, err)
	m.Assets = map[string]string{"ui": "assets/ui", "config": "assets/config"}
	raw, err := json.Marshal(m)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(src, "module.json"), raw, 0600))
	for _, dir := range m.Assets {
		check(t, os.MkdirAll(filepath.Join(src, dir), 0700))
		check(t, os.WriteFile(filepath.Join(src, dir, "content"), []byte(dir), 0600))
	}
	_, before, err := h.PreviewDigest(ctx, src)
	check(t, err)
	file := filepath.Join(src, "assets/ui/content")
	check(t, os.Rename(file, file+".new"))
	_, after, err := h.PreviewDigest(ctx, src)
	check(t, err)
	if before == after {
		t.Fatal("ignored asset path change")
	}
	install, err := h.PrepareInstall(ctx, src, m.Permissions, after)
	check(t, err)
	_, err = install(ctx)
	check(t, err)
	check(t, h.Enable(ctx, m.Name))
	check(t, h.CopyProgram(ctx, h.Ready(m.Name), 0, t.TempDir()))
}

func TestAssetsQueuedManifestChange(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	src := t.TempDir()
	manifest := filepath.Join(src, "module.json")
	check(t, os.MkdirAll(filepath.Join(src, "assets/ui"), 0700))
	check(t, os.WriteFile(manifest, []byte(`{"name":"first","version":"1","protocol":1,"assets":{"ui":"assets/ui"}}`), 0600))
	m, digest, err := h.PreviewDigest(ctx, src)
	check(t, err)
	install, err := h.PrepareInstall(ctx, src, m.Permissions, digest)
	check(t, err)
	kept := filepath.Join(h.root, "other", "package", "assets/ui", "kept")
	check(t, os.MkdirAll(filepath.Dir(kept), 0700))
	check(t, os.WriteFile(kept, []byte("original"), 0600))
	check(t, os.WriteFile(manifest, []byte(`{"name":"other","version":"1","protocol":1,"assets":{"ui":"assets/ui"}}`), 0600))
	if _, err := install(ctx); err == nil {
		t.Fatal("installed a different module")
	}
	if got, err := os.ReadFile(kept); err != nil || string(got) != "original" {
		t.Fatal("cleaned up another module", err)
	}
}
