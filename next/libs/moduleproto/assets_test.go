package moduleproto

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestAssetsPaths(t *testing.T) {
	const manifest = `{"name":"sample","protocol":1,"version":"1","assets":{"ui":"assets/ui"}}`
	dir := t.TempDir()
	ui := filepath.Join(dir, "assets/ui")
	if err := os.MkdirAll(filepath.Join(ui, "chunks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "chunks/index.js"), []byte("code"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPackage(dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(manifest, "assets/ui", "assets/../data", 1),
		strings.Replace(manifest, "assets/ui", "assets/web", 1),
		strings.Replace(manifest, `"ui":"assets/ui"`, `"../data":"assets/../data"`, 1),
		strings.Replace(manifest, `"assets"`, `"events":["changed"],"assets"`, 1),
		strings.Replace(manifest, `"assets"`, `"permissions":{"methods":["core.agent.list"]},"assets"`, 1),
	} {
		if _, err := decode(strings.NewReader(bad), nil); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	for _, name := range []string{"extra", "assets/unknown", "assets/ui/chunks/pipe", "assets/ui/chunks/link", "assets/ui/alias"} {
		path := filepath.Join(dir, name)
		var err error
		switch filepath.Base(path) {
		case "pipe":
			err = syscall.Mkfifo(path, 0600)
		case "link":
			err = os.Symlink("index.js", path)
		case "alias":
			err = os.Symlink("chunks", path)
		default:
			err = os.WriteFile(path, nil, 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPackage(dir, nil); err == nil {
			t.Errorf("accepted %s", name)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
