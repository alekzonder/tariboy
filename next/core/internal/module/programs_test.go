package module

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func programFixture(t *testing.T, name string) string {
	t.Helper()
	dir := fixture(t, name)
	check(t, os.WriteFile(filepath.Join(dir, "module.json"), fmt.Appendf(nil, `{"name":%q,"version":"1","protocol":1,"binary":"program",
 "services":[{"name":"text","methods":["run"]}],
 "tools":[{"name":"run","method":"text.run"}],
 "programs":[{"name":"tcount","tools":["run"]}]}`, name), 0600))
	check(t, os.WriteFile(filepath.Join(dir, "tcount"), []byte("first"), 0700))
	return dir
}

func TestApprovedProgram(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := programFixture(t, "sample")
	m, digest, err := h.PreviewDigest(ctx, dir)
	check(t, err)
	client := filepath.Join(dir, "tcount")
	install, err := h.PrepareInstall(ctx, dir, m.Permissions, digest)
	check(t, err)
	check(t, os.WriteFile(client, []byte("changed"), 0700))
	if _, err = install(ctx); err == nil {
		t.Fatal("installed unapproved client")
	}
	if _, err := os.Lstat(filepath.Join(h.root, m.Name, "package", "tcount")); !os.IsNotExist(err) {
		t.Fatal("left unapproved client in package", err)
	}
	if _, err = h.PrepareInstall(ctx, dir, m.Permissions, digest); err == nil {
		t.Fatal("preview ignored changed client")
	}
	check(t, os.Remove(client))
	check(t, os.Symlink("program", client))
	if _, err = h.Preview(ctx, dir); err == nil {
		t.Fatal("accepted linked client")
	}
	check(t, os.Remove(client))
	check(t, os.WriteFile(client, nil, 0600))
	if _, err = h.Preview(ctx, dir); err == nil {
		t.Fatal("accepted non-executable client")
	}
	check(t, os.Chmod(client, 0700))
	check(t, os.WriteFile(filepath.Join(dir, "extra"), nil, 0700))
	if _, err = h.Preview(ctx, dir); err == nil {
		t.Fatal("accepted extra file")
	}
}

func TestProgramRecovery(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	dir := programFixture(t, "sample")
	root := filepath.Join(h.root, "sample")
	dest := filepath.Join(root, "package")
	check(t, os.MkdirAll(dest, 0700))
	check(t, os.Mkdir(filepath.Join(root, "data"), 0700))
	kept := filepath.Join(root, "data", "retained")
	check(t, os.WriteFile(kept, []byte("keep"), 0600))
	for _, name := range []string{"program", "tcount", "extra"} {
		check(t, os.WriteFile(filepath.Join(dest, name), []byte("partial"), 0700))
	}
	if _, err := h.Install(ctx, dir, moduleproto.Permissions{}); err == nil {
		t.Fatal("accepted unknown file")
	}
	check(t, os.Remove(filepath.Join(dest, "extra")))
	_, err := h.Install(ctx, dir, moduleproto.Permissions{})
	check(t, err)
	check(t, os.Rename(dest, filepath.Join(h.root, ".removing-sample")))
	check(t, h.Enable(ctx, "sample"))
	if b, err := os.ReadFile(kept); err != nil || string(b) != "keep" {
		t.Fatal("lost private data", err)
	}
	check(t, h.Disable(ctx, "sample"))
	check(t, os.WriteFile(filepath.Join(dest, "tcount"), []byte("changed"), 0700))
	if h.Enable(ctx, "sample") == nil {
		t.Fatal("launched with modified client")
	}
}

func TestProgramConflictRecheckedAfterPreview(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	first, other := programFixture(t, "sample"), programFixture(t, "another")
	catalog := h.hooks.Catalog
	h.hooks.Catalog = func() moduleproto.Permissions {
		h.hooks.Catalog = catalog
		_, err := h.Install(ctx, first, moduleproto.Permissions{})
		check(t, err)
		return catalog()
	}
	if _, err := h.Install(ctx, other, moduleproto.Permissions{}); err == nil {
		t.Fatal("conflicting concurrent installation")
	}
	if _, err := h.Preview(ctx, other); err == nil {
		t.Fatal("preview accepted conflicting command")
	}
}

func TestOnlyLiveVerifiedProgramCopies(t *testing.T) {
	h := newHost(t)
	ctx := t.Context()
	_, err := h.Install(ctx, programFixture(t, "sample"), moduleproto.Permissions{})
	check(t, err)
	check(t, h.Enable(ctx, "sample"))
	session := h.Ready("sample")
	bin := t.TempDir()
	dest := filepath.Join(bin, "tcount")
	check(t, h.CopyProgram(ctx, session, 0, bin))
	if b, err := os.ReadFile(dest); err != nil || string(b) != "first" {
		t.Fatal(string(b), err)
	}
	check(t, os.Remove(dest))
	check(t, os.WriteFile(filepath.Join(h.root, "sample", "package", "tcount"), []byte("tampered"), 0700))
	if h.CopyProgram(ctx, session, 0, bin) == nil {
		t.Fatal("copied tampered client")
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("unverified client left in bin", err)
	}
	check(t, h.Disable(ctx, "sample"))
	check(t, os.WriteFile(filepath.Join(h.root, "sample", "package", "tcount"), []byte("first"), 0700))
	if h.CopyProgram(ctx, session, 0, bin) == nil {
		t.Fatal("copied disabled client")
	}
}
