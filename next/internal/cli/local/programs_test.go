package local

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProgramOwnership(t *testing.T) {
	fixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "module.json")
	manifest := `{"name":"first","version":"1","protocol":1,"binary":"server",
		"services":[{"name":"text","methods":["run"]}],
		"tools":[{"name":"run","method":"text.run"}],
		"programs":[{"name":"tclient","tools":["run"]}]}`
	check(t, os.WriteFile(path, []byte(manifest), 0600))
	for _, name := range []string{"server", "tclient"} {
		check(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0700))
	}
	p := map[string]any{"name": "tclient", "path": dir}
	link := filepath.Join(os.Getenv("HOME"), ".local/bin/tclient")
	for range 2 {
		var out bytes.Buffer
		check(t, Program("module.link", p, true, &out))
		if !strings.Contains(out.String(), link) {
			t.Fatal(out.String())
		}
	}
	target, err := os.Readlink(link)
	check(t, err)
	check(t, os.WriteFile(path, []byte(strings.Replace(manifest, "first", "second", 1)), 0600))
	if err := Program("module.link", p, true, io.Discard); err == nil || !strings.Contains(err.Error(), "belongs to first") {
		t.Fatalf("another module claimed tclient: %v", err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatal(got, err)
	}
	check(t, Program("module.unlink", p, true, io.Discard))
	for _, path := range []string{link, target} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal(path, err)
		}
	}
}

func TestPublishLinkRejectsChangedTarget(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "tclient")
	check(t, os.Symlink("replacement", link))
	if err := publishLink(link, "next", "previous", dir); err == nil {
		t.Fatal("replaced a link changed during installation")
	}
	if got, err := os.Readlink(link); err != nil || got != "replacement" {
		t.Fatal(got, err)
	}
}
