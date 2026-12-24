package core

import (
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core/internal/module"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func TestAssetsGrant(t *testing.T) {
	ctx := t.Context()
	r := openLoop(t, Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets/ui"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "assets/private"), 0700); err != nil {
		t.Fatal(err)
	}
	const manifest = `{"name":"sample","version":"1","protocol":1,"assets":{"ui":"assets/ui","private":"assets/private"},"private_assets":["private"]}`
	for name, body := range map[string]string{"module.json": manifest, "assets/ui/index.js": "approved"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Modules.Install(ctx, dir, moduleproto.Permissions{}); err != nil {
		t.Fatal(err)
	}
	const method = "core.module.assets"
	session := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "reader", Permissions: moduleproto.Permissions{Methods: []string{method}}}}
	r.Services.host = &testModules{session: session}
	reg := r.moduleRegistry(session)
	params := map[string]string{"kind": "ui"}
	read := func(want int) []moduleproto.Asset {
		t.Helper()
		var got []moduleproto.Asset
		if err := reg.Call(ctx, method, params, &got); err != nil || len(got) != want {
			t.Fatalf("want %d assets, got %v, %v", want, got, err)
		}
		return got
	}
	read(0)
	if err := r.Modules.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	params = map[string]string{}
	read(0)
	params["kind"] = "private"
	read(0)
	owner := &module.Session{Context: ctx, Manifest: moduleproto.Manifest{Name: "sample", Permissions: session.Manifest.Permissions}}
	r.Services.host = &testModules{session: owner}
	reg = r.moduleRegistry(owner)
	if a := read(1)[0]; a.Name != "sample" || filepath.Base(a.Dir) != "private" {
		t.Fatal(a)
	}
	r.Services.host = &testModules{session: session}
	reg = r.moduleRegistry(session)
	params["kind"] = "ui"
	a := read(1)[0]
	if a.Name != "sample" || a.Version != "1" {
		t.Fatal(a)
	}
	snap, err := moduleproto.ReadAssets(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Modules.Disable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	read(0)
	if err := r.Modules.Enable(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Dir, "index.js"), []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	other := strings.Replace(manifest, "sample", "other", 1)
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(other), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Modules.Install(ctx, dir, moduleproto.Permissions{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Modules.Enable(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	before := read(1)[0]
	if got := before.Name; got != "other" {
		t.Fatal("corrupt module still visible", got)
	}
	if _, err := moduleproto.ReadAssets(a); err == nil {
		t.Fatal("stale descriptor accepted changed files")
	}
	if b, err := fs.ReadFile(snap, "index.js"); err != nil || string(b) != "approved" {
		t.Fatal("snapshot changed", err)
	}
	// The diagnostic for "sample" runs after "other" has been verified.
	assertWithdrawn := func(change func()) {
		t.Helper()
		warned := false
		logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.MessageKey && !warned {
				warned = true
				change()
			}
			return a
		}}))
		if got, err := r.host.Assets(ctx, session.Manifest.Name, "ui", logger); err != nil || len(got) != 0 {
			t.Fatal("published withdrawn module", got, err)
		}
		if !warned {
			t.Fatal("missing diagnostic for damaged package")
		}
	}
	assertWithdrawn(func() {
		if err := r.Modules.Disable(ctx, "other"); err != nil {
			t.Fatal(err)
		}
	})
	if err := r.Modules.Enable(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	assertWithdrawn(func() {
		if err := r.Modules.Uninstall(ctx, "other", false); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "assets/ui/index.js"), []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Modules.Install(ctx, dir, moduleproto.Permissions{}); err != nil {
			t.Fatal(err)
		}
		if err := r.Modules.Enable(ctx, "other"); err != nil {
			t.Fatal(err)
		}
	})
	if after := read(1)[0]; after.Digest == before.Digest {
		t.Fatal("stale descriptor after replacement")
	}
	session.Manifest.Permissions.Methods = nil
	if err := reg.Call(ctx, method, params, nil); err == nil {
		t.Fatal("grant revocation ignored")
	}
}
