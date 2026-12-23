package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalModulePrograms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TARIBOY_CONFIG", filepath.Join(home, "missing"))
	bin := filepath.Join(home, ".local", "bin")
	link := filepath.Join(bin, "tsample")
	dir := t.TempDir()
	client := filepath.Join(dir, "tsample")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(os.MkdirAll(bin, 0700))
	check(os.WriteFile(filepath.Join(dir, "module.json"), []byte(`{"name":"sample","version":"1","protocol":1,"binary":"server",
  "services":[{"name":"text","methods":["run"]}],
  "tools":[{"name":"run","method":"text.run"}],
  "programs":[{"name":"tsample","tools":["run"]}]}`), 0600))
	check(os.WriteFile(filepath.Join(dir, "server"), []byte("server"), 0700))
	check(os.WriteFile(client, []byte("original"), 0700))
	run := func(args ...string) error {
		return Run(t.Context(), append([]string{"module"}, args...), nil, io.Discard, io.Discard)
	}
	install := func() error { return run("link", dir, "tsample") }
	unlink := func() error { return run("unlink", "tsample") }
	if run("link", dir, "server") == nil {
		t.Fatal("linked server")
	}
	check(os.WriteFile(link, []byte("foreign"), 0700))
	if install() == nil || unlink() == nil {
		t.Fatal("overwrote occupied path")
	}
	if data, err := os.ReadFile(link); err != nil || string(data) != "foreign" {
		t.Fatal(string(data), err)
	}
	check(os.Remove(link))
	check(install())
	// Recreate an interruption after copying the client but before publishing its link.
	check(os.Remove(link))
	check(install())
	check(os.WriteFile(client, []byte("updated"), 0700))
	if data, err := os.ReadFile(link); err != nil || string(data) != "original" {
		t.Fatal(string(data), err)
	}
	check(install())
	if data, err := os.ReadFile(link); err != nil || string(data) != "updated" {
		t.Fatal(string(data), err)
	}
	check(unlink())
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("link retained", err)
	}
	check(install())
	check(os.WriteFile(link, []byte("tampered"), 0700))
	if unlink() == nil || install() == nil {
		t.Fatal("changed copy accepted")
	}
	check(os.Remove(link))
	check(os.Symlink(client, link))
	if unlink() == nil || install() == nil {
		t.Fatal("foreign symlink accepted")
	}
	if target, err := os.Readlink(link); err != nil || target != client {
		t.Fatal(target, err)
	}
}
