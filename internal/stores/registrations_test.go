package stores

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/tbox/imagekit"
)

func TestRegistrationsReadOnlyNamesAndSources(t *testing.T) {
	t.Parallel()
	catalog, db := openCatalogWithReader(t, t.TempDir(), nil)
	defer db.Close()
	want := Store{Name: "team", Source: "https://example.org/team.git"}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO image_stores(name,source,ref) VALUES(?,?,'release')`, want.Name, want.Source); err != nil {
		t.Fatal(err)
	}
	got, err := catalog.Registrations(t.Context())
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("Registrations = %#v, %v, want only %#v", got, err, want)
	}
}

func TestRegistrationsReadErrors(t *testing.T) {
	t.Parallel()
	catalog := New(nil, t.TempDir(), nil)
	if _, err := catalog.Registrations(t.Context()); !errors.Is(err, errDatabaseUnavailable) {
		t.Fatalf("Registrations without a database = %v", err)
	}

	catalog, db := openCatalogWithReader(t, t.TempDir(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := catalog.Registrations(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Registrations after cancellation = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Registrations(t.Context()); err == nil {
		t.Fatal("Registrations succeeded on a closed database")
	}
}

func TestSharedStoreRegistry(t *testing.T) {
	t.Parallel()
	ctx, base := t.Context(), t.TempDir()
	c, db := openCatalog(t, base)
	defer db.Close()
	reg := imagekit.StoreRegistry(base)
	source := t.TempDir()
	if _, err := c.Add(ctx, "daemon", source, ""); err != nil {
		t.Fatal(err)
	}
	if s, err := reg.Get("daemon"); err != nil || reg.Root(s) != source {
		t.Fatalf("shared daemon registration = %+v, %v", s, err)
	}
	if _, err := reg.Add(ctx, "cli", source, ""); err != nil {
		t.Fatal(err)
	}
	if err := reg.Remove("daemon"); err != nil {
		t.Fatal(err)
	}
	if rows, err := c.Registrations(ctx); err != nil || len(rows) != 1 || rows[0].Name != "cli" {
		t.Fatalf("status = %+v, %v", rows, err)
	}
	if detail, err := c.SetAuto(ctx, "cli", 1, nil); err != nil || detail.Auto.IntervalMinutes != 1 {
		t.Fatalf("auto policy = %+v, %v", detail, err)
	}
	if err := reg.Remove("cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Add(ctx, "cli", source, ""); err != nil {
		t.Fatal(err)
	}
	if detail, err := c.Detail(ctx, "cli"); err != nil || detail.Auto.IntervalMinutes != 0 {
		t.Fatalf("old policy survived re-registration = %+v, %v", detail, err)
	}
	if _, err := c.Remove(ctx, "cli"); err != nil {
		t.Fatal(err)
	}
	if rows, err := reg.List(); err != nil || len(rows) != 0 {
		t.Fatalf("deleted Stores = %+v, %v", rows, err)
	}
}

func TestSharedStoreMigration(t *testing.T) {
	t.Parallel()
	ctx, base := t.Context(), t.TempDir()
	c, db := openCatalog(t, base)
	defer db.Close()
	if _, err := db.Exec("INSERT INTO image_stores(name,source,auto_interval_minutes) VALUES('old',?,10)", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	reg := imagekit.StoreRegistry(base)
	if _, err := reg.Add(ctx, "cli", t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	if detail, err := c.Detail(ctx, "old"); err != nil || detail.Auto.IntervalMinutes != 10 {
		t.Fatalf("old registration = %+v, %v", detail, err)
	}
	if list, err := reg.List(); err != nil || len(list) != 2 {
		t.Fatalf("merged catalog = %+v, %v", list, err)
	}
}

// Sequential because newRefRepo isolates Git through the process environment.
func TestSharedGitCheckout(t *testing.T) {
	repo := newRefRepo(t)
	ctx, base := t.Context(), t.TempDir()
	c, db := openCatalog(t, base)
	defer db.Close()
	reg := imagekit.StoreRegistry(base)
	entry, err := c.Add(ctx, "repo", repo.url, "v1")
	if err != nil {
		t.Fatal(err)
	}
	s, err := reg.Get("repo")
	if err != nil || s.Commit != repo.a || s.Ref != "v1" || reg.Root(s) != entry.Path {
		t.Fatalf("shared clone = %+v, %v", s, err)
	}
	reg.Git.AllowLocal = true
	if _, err := reg.SetRef(ctx, "repo", "main"); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Detail(ctx, "repo"); err != nil || d.Ref != "main" || d.Commit != repo.b {
		t.Fatalf("updated clone = %+v, %v", d, err)
	}
	if _, err := c.SetRef(ctx, "repo", "release"); err != nil {
		t.Fatal(err)
	}
	if s, err := reg.Get("repo"); err != nil || s.Ref != "release" || s.Commit != repo.a {
		t.Fatalf("daemon ref change = %+v, %v", s, err)
	}
}

func TestSharedArchiveStore(t *testing.T) {
	t.Parallel()
	ctx, base := t.Context(), t.TempDir()
	c, db := openCatalog(t, base)
	defer db.Close()
	reg := imagekit.StoreRegistry(base)
	s := registration{Name: "archive", Kind: imagekit.StoreURL, Source: "https://example.org/store.tar.gz"}
	if err := os.MkdirAll(reg.Root(s), 0700); err != nil {
		t.Fatal(err)
	}
	if err := reg.Save([]registration{s}); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Detail(ctx, s.Name); err != nil || d.Path != reg.Root(s) {
		t.Fatalf("archive = %+v, %v", d, err)
	}
	if _, err := c.SetRef(ctx, s.Name, "main"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("archive ref = %v", err)
	}
}

func TestSharedCatalogLockTimeout(t *testing.T) {
	t.Parallel()
	ctx, base := t.Context(), t.TempDir()
	c, db := openCatalog(t, base)
	defer db.Close()
	unlock, err := imagekit.StoreRegistry(base).Lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, _, err := c.PrepareWorkflowBuildContext(ctx, "demo/flow", time.Millisecond); !errors.Is(err, ErrCatalogBusy) {
		t.Fatalf("busy catalog = %v", err)
	}
}
