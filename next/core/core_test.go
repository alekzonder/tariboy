package core_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
)

func TestOwnerAndReopen(t *testing.T) {
	dir := t.TempDir()
	options := core.Options{BaseDir: dir, RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"}
	r, err := core.Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if other, err := core.Open(options); err == nil {
		other.Close()
		t.Fatal("second owner")
	}
	ctx := context.Background()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(ctx); err == nil {
		t.Fatal("double start")
	}
	if err := r.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal("second close", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "core.db")); err != nil {
		t.Fatal(err)
	}
	second, err := core.Open(options)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
}
func TestNoWriteOnUnknownStorage(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "config.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	r, err := core.Open(core.Options{BaseDir: base, RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err == nil {
		r.Close()
		t.Fatal("unknown format accepted")
	}
	files, err := os.ReadDir(base)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

func TestEmptyRegistry(t *testing.T) {
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if mods, err := r.Modules.List(t.Context()); err != nil || len(mods) != 0 {
		t.Fatal(mods, err)
	}
	if _, err := r.Services.Call(t.Context(), "missing.sample.method", nil); err == nil {
		t.Fatal("uninstalled provider reachable")
	}
}

func TestOperationsRecovery(t *testing.T) {
	opts := core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true"}
	r, err := core.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(opts.BaseDir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("INSERT INTO operations(kind,title,initiator,executor,request_id,status,created) VALUES('build','','','','','running',1)"); err != nil {
		t.Fatal(err)
	}
	r, err = core.Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	op, err := r.Operations.Get(t.Context(), 1)
	if err != nil || op.Status != "interrupted" {
		t.Fatal(op, err)
	}
}
