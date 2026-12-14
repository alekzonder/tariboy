package onboarding

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/modules/stores/catalogdb"
	storedb "github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/storeproto"
	"github.com/alekzonder/tariboy/internal/stores"
)

type fixture struct {
	svc     *Service
	db      *storedb.Store
	catalog *stores.Catalog
	source  string
	builds  atomic.Int32
}

// newFixture returns a service whose default Store is a local directory, so
// no test reaches the network.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	path := filepath.Join(base, "tariboyd.db")
	storetest.Seed(t, path)
	db, err := storedb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	source := t.TempDir()
	if err := os.MkdirAll(filepath.Join(source, "images", "basic"), 0o700); err != nil {
		t.Fatal(err)
	}
	images := &image.Store{Dir: filepath.Join(base, "images")}
	workdir := t.TempDir()
	catalogDB, err := catalogdb.OpenDB(workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { catalogDB.Close() })
	f := &fixture{db: db, source: source, catalog: stores.New(catalogDB, workdir, images)}
	f.svc = &Service{
		DB: db, Catalog: f.catalog, Images: images, Source: source,
		Build: func(_ context.Context, selector string) error {
			f.builds.Add(1)
			if selector != DefaultStoreName+"/"+StarterImage && !strings.HasSuffix(selector, "/"+StarterImage) {
				t.Errorf("selector = %q", selector)
			}
			return plantImage(t, images, image.Ref{Name: StarterImage, Tag: "latest"})
		},
	}
	return f
}

func plantImage(t *testing.T, st *image.Store, ref image.Ref) error {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("hi"), 0o600); err != nil {
		return err
	}
	src := &imagefile.V2{SchemaVersion: 2, Dir: dir, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}
	_, err := image.BuildV2(src, imagefile.ResolveRoots{}, ref, st, time.Now, nil)
	return err
}

func (f *fixture) key(t *testing.T) string {
	t.Helper()
	v, _, err := f.db.ConfigGet(ConfigKey)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRunRegistersDefaultStoreAndBuildsBasicOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.Run(ctx)
	f.svc.Run(ctx)
	list, err := f.svc.Catalog.List(ctx)
	if err != nil || len(list) != 1 || list[0].Name != DefaultStoreName {
		t.Fatalf("stores = %#v, %v", list, err)
	}
	if got := f.key(t); got != "registered" {
		t.Fatalf("key = %q, want registered", got)
	}
	if n := f.builds.Load(); n != 1 {
		t.Fatalf("builds = %d, want 1", n)
	}
	st := f.svc.Status(ctx, false)
	if st.DefaultStore.State != "registered" || st.StarterImage.State != "ready" || st.StarterImage.Ref != "basic:latest" {
		t.Fatalf("status = %#v", st)
	}
}

func TestRunKeepsExistingStoreAndBasicImage(t *testing.T) {
	for _, name := range []string{DefaultStoreName, "mine"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			// "mine" carries the default source under another name.
			if _, err := f.svc.Catalog.Add(ctx, name, f.source, ""); err != nil {
				t.Fatal(err)
			}
			if err := plantImage(t, f.svc.Images, image.Ref{Name: StarterImage, Tag: "1.0.0"}); err != nil {
				t.Fatal(err)
			}
			f.svc.Run(ctx)
			list, _ := f.svc.Catalog.List(ctx)
			if len(list) != 1 || list[0].Name != name {
				t.Fatalf("stores = %#v", list)
			}
			if n := f.builds.Load(); n != 0 {
				t.Fatalf("builds = %d, want 0", n)
			}
			st := f.svc.Status(ctx, false)
			if st.DefaultStore.State != "registered" || st.DefaultStore.Name != name || st.StarterImage.State != "skipped" || st.StarterImage.Ref != "basic:1.0.0" {
				t.Fatalf("status = %#v", st)
			}
		})
	}
}

func TestRunNeverReaddsARemovedStore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.Run(ctx)
	removed, err := f.catalog.Remove(ctx, DefaultStoreName)
	if err != nil {
		t.Fatal(err)
	}
	if err := MarkRemoved(f.db, removed, f.source); err != nil {
		t.Fatal(err)
	}
	f.svc.Run(ctx)
	if list, _ := f.svc.Catalog.List(ctx); len(list) != 0 {
		t.Fatalf("stores = %#v, want none", list)
	}
	if st := f.svc.Status(ctx, false); st.DefaultStore.State != "removed" {
		t.Fatalf("status = %#v", st)
	}
}

func TestMarkRemovedIgnoresOtherStores(t *testing.T) {
	f := newFixture(t)
	if err := MarkRemoved(f.db, storeproto.Registration{Name: "other", Source: "/x"}, f.source); err != nil {
		t.Fatal(err)
	}
	if got := f.key(t); got != "" {
		t.Fatalf("key = %q, want absent", got)
	}
	if err := MarkRemoved(f.db, storeproto.Registration{Name: "fork", Source: f.source}, f.source); err != nil {
		t.Fatal(err)
	}
	if got := f.key(t); got != "removed" {
		t.Fatalf("key = %q, want removed", got)
	}
}

func TestRunRecordsFailureAndRetriesOnNextRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	good := f.svc.Source
	f.svc.Source = filepath.Join(good, "missing")
	f.svc.Run(ctx)
	st := f.svc.Status(ctx, false)
	if st.DefaultStore.State != "failed" || st.DefaultStore.Error == "" || f.key(t) != "failed" {
		t.Fatalf("status = %#v, key %q", st, f.key(t))
	}
	if st.StarterImage.State != "pending" || st.StarterImage.Error == "" {
		t.Fatalf("starter = %#v, want pending with a reason", st.StarterImage)
	}
	f.svc.Source = good
	f.svc.Run(ctx)
	if st := f.svc.Status(ctx, false); st.DefaultStore.State != "registered" || st.StarterImage.State != "ready" {
		t.Fatalf("status after retry = %#v", st)
	}
}

func TestBuildFailureNamesMissingTool(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PATH", t.TempDir())
	f.svc.Build = func(context.Context, string) error { return errors.New("npx: not found") }
	f.svc.Run(context.Background())
	st := f.svc.Status(context.Background(), false)
	if st.StarterImage.State != "failed" || !strings.HasPrefix(st.StarterImage.Error, "npx is missing: install Node.js") {
		t.Fatalf("starter = %#v", st.StarterImage)
	}
}

func TestStatusReportsOffDaemonAsFailed(t *testing.T) {
	f := newFixture(t)
	f.svc.Off = true
	st := f.svc.Status(context.Background(), false)
	if st.DefaultStore.State != "failed" || !strings.Contains(st.DefaultStore.Error, "TARIBOY_ONBOARDING=off") {
		t.Fatalf("status = %#v", st)
	}
	if st.DefaultStore.Name != DefaultStoreName || st.DefaultStore.Source != f.source {
		t.Fatalf("store identity = %#v", st.DefaultStore)
	}
}

func TestRetryRunsOneRoutineAtATime(t *testing.T) {
	f := newFixture(t)
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	f.svc.Build = func(context.Context, string) error {
		f.builds.Add(1)
		started <- struct{}{}
		<-release
		return plantImage(t, f.svc.Images, image.Ref{Name: StarterImage, Tag: "latest"})
	}
	ctx, cancel := context.WithCancel(context.Background())
	f.svc.Off = true
	done := make(chan struct{})
	go func() { f.svc.Start(ctx); close(done) }()
	waitFor(t, func() bool { return f.svc.started() })
	if st := f.svc.Retry(t.Context()); st.DefaultStore.State == "failed" {
		t.Fatalf("retry status = %#v, want a running state", st)
	}
	<-started
	if st := f.svc.Retry(t.Context()); st.StarterImage.State != "building" {
		t.Fatalf("second retry status = %#v, want building", st)
	}
	close(release)
	waitFor(t, func() bool { return f.svc.Status(ctx, false).StarterImage.State == "ready" })
	cancel()
	<-done
	if n := f.builds.Load(); n != 1 {
		t.Fatalf("builds = %d, want 1", n)
	}
}

// The build publishes basic before it returns; until then the image is the
// routine's own build, not a pre-existing one.
func TestStatusKeepsBuildingWhileTheBuildFinishes(t *testing.T) {
	f := newFixture(t)
	published := make(chan struct{})
	release := make(chan struct{})
	f.svc.Build = func(context.Context, string) error {
		err := plantImage(t, f.svc.Images, image.Ref{Name: StarterImage, Tag: "latest"})
		close(published)
		<-release
		return err
	}
	done := make(chan struct{})
	go func() { f.svc.Run(context.Background()); close(done) }()
	<-published
	st := f.svc.Status(context.Background(), false)
	close(release)
	<-done
	if st.StarterImage.State != StateBuilding {
		t.Fatalf("starter while the build finishes = %#v, want building", st.StarterImage)
	}
}

func TestHarnessesAreCachedUntilRefresh(t *testing.T) {
	f := newFixture(t)
	t.Setenv("PATH", t.TempDir())
	first := f.svc.Status(context.Background(), false).Harnesses
	if len(first) != 4 || first[0].Found {
		t.Fatalf("harnesses = %#v", first)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if got := f.svc.Status(context.Background(), false).Harnesses; got[0].Found {
		t.Fatal("cached harness data changed without refresh")
	}
	if got := f.svc.Status(context.Background(), true).Harnesses; !got[0].Found {
		t.Fatal("refresh did not detect claude")
	}
}

type statusCatalog struct {
	*stores.Catalog
	registrations []storeproto.Registration
	err           error
	listed        bool
}

func (c *statusCatalog) Registrations(context.Context) ([]storeproto.Registration, error) {
	return c.registrations, c.err
}

func (c *statusCatalog) List(ctx context.Context) ([]storeproto.Registration, error) {
	c.listed = true
	return c.Catalog.List(ctx)
}

func TestStatusReadsOnlyRegistrations(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	catalog := &statusCatalog{
		Catalog:       f.catalog,
		registrations: []storeproto.Registration{{Name: "mine", Source: f.source}},
	}
	f.svc.Catalog = catalog
	want := DefaultStore{State: StateRegistered, Name: "mine", Source: f.source}
	if got := f.svc.Status(t.Context(), false).DefaultStore; got != want {
		t.Fatalf("default Store = %#v, want %#v", got, want)
	}

	catalog.err = errors.New("registration read failed")
	want = DefaultStore{State: StateFailed, Name: DefaultStoreName, Source: f.source, Error: catalog.err.Error()}
	if got := f.svc.Status(t.Context(), false).DefaultStore; got != want {
		t.Fatalf("default Store = %#v, want %#v", got, want)
	}
	if catalog.listed {
		t.Fatal("Status called List")
	}

	f.svc.Run(t.Context())
	if !catalog.listed {
		t.Fatal("setup skipped List")
	}
}

// A clone or a build holds the catalog lock for minutes; the status the UI
// polls must not wait for it.
func TestStatusDoesNotWaitForTheCatalogLock(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(f.source, "images", "basic", "Tariboyfile.yaml"), []byte("schema_version: 2\nplugins: []\nprompts: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Catalog.Add(ctx, DefaultStoreName, f.source, ""); err != nil {
		t.Fatal(err)
	}
	_, release, err := f.catalog.PrepareBuild(ctx, DefaultStoreName+"/"+StarterImage)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	done := make(chan Status, 1)
	go func() { done <- f.svc.Status(ctx, false) }()
	select {
	case st := <-done:
		if st.DefaultStore.State != StateRegistered {
			t.Fatalf("status = %#v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Status waited for the catalog lock")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type delayedAdd struct {
	Catalog
	f    *fixture
	name string
	lost bool
}

func (d delayedAdd) Add(ctx context.Context, _, source, ref string) (storeproto.Registration, error) {
	reg, err := d.Catalog.Add(ctx, d.name, source, ref)
	if err != nil {
		return reg, err
	}
	removed, err := d.f.catalog.Remove(ctx, reg.Name)
	if err != nil {
		return reg, err
	}
	if err := MarkRemoved(d.f.db, removed, source); err != nil {
		return reg, err
	}
	if d.lost {
		return storeproto.Registration{}, errors.New("lost acknowledgement")
	}
	return reg, nil
}

func TestOnboardingRemovalBeforeAddReply(t *testing.T) {
	for _, name := range []string{DefaultStoreName, "alias"} {
		for _, lost := range []bool{false, true} {
			f := newFixture(t)
			f.svc.Catalog = delayedAdd{f.catalog, f, name, lost}
			f.svc.Run(t.Context())
			if got := f.key(t); got != StateRemoved {
				t.Errorf("name=%s lost=%v marker=%q", name, lost, got)
			}
			restarted := &Service{DB: f.db, Catalog: f.catalog, Images: f.svc.Images, Source: f.source, Build: f.svc.Build}
			restarted.Run(t.Context())
			if got := restarted.Status(t.Context(), false); got.DefaultStore.State != StateRemoved || f.builds.Load() != 0 {
				t.Errorf("name=%s lost=%v restarted=%+v builds=%d", name, lost, got, f.builds.Load())
			}
		}
	}
}
