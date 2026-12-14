package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/moduleapi"
	"github.com/alekzonder/tariboy/internal/moduleapi/moduleapitest"
	"github.com/alekzonder/tariboy/internal/onboarding"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/store/storetest"
	"github.com/alekzonder/tariboy/internal/storeproto"
)

type setupCatalogStub struct {
	add func(context.Context, string, string, string) (storeproto.Registration, error)
}

func (c setupCatalogStub) Registrations(context.Context) ([]storeproto.Registration, error) {
	return nil, modproto.ModuleUnavailable("stores")
}

func (c setupCatalogStub) List(context.Context) ([]storeproto.Registration, error) {
	return []storeproto.Registration{{Name: "custom", Source: "test"}}, nil
}

func (c setupCatalogStub) Add(ctx context.Context, name, source, ref string) (storeproto.Registration, error) {
	return c.add(ctx, name, source, ref)
}

func setupClient(t *testing.T, s *onboarding.Service) *modkit.Client {
	t.Helper()
	s.DB = storetest.Open(t)
	s.Images = &image.Store{Dir: t.TempDir()}
	c := &moduleSetupCallbacks{cctx: &registry.Ctx{Store: s.DB, Onboarding: s}}
	return moduleapitest.NewComposeClient(t, moduleapi.Config{SetupCallbacks: c})
}

func TestModuleSetupClaim(t *testing.T) {
	t.Parallel()
	for _, off := range []bool{false, true} {
		s := &onboarding.Service{Off: off, CatalogStartupWait: 7 * time.Second}
		client := setupClient(t, s)
		for i := range 2 {
			got, err := client.SetupClaim(t.Context())
			if err != nil || got.Source != onboarding.DefaultStoreSource || got.Automatic == off || got.Claimed != (i == 0 && !off) || got.CatalogStartupWait != s.CatalogStartupWait {
				t.Fatalf("off %v, claim %d = %+v, %v", off, i, got, err)
			}
		}
	}
}

func TestModuleSetupFacts(t *testing.T) {
	t.Parallel()
	s := &onboarding.Service{}
	client := setupClient(t, s)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	src := &imagefile.V2{SchemaVersion: 2, Dir: dir, Prompts: []imagefile.PromptEntry{{File: "./prompt.md"}}}
	for _, ref := range []image.Ref{{Name: "basic", Tag: "v1"}, {Name: "basic", Tag: "latest"}, {Name: "other", Tag: "latest"}} {
		if _, err := image.BuildV2(src, imagefile.ResolveRoots{}, ref, s.Images, time.Now, nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		got, err := client.SetupFacts(t.Context())
		if err != nil || got.Marker != "" || len(got.Tags) != 2 || got.Tags[0].Tag != "latest" || got.Tags[1].Tag != "v1" || got.Tags[0].BuiltAt == "" {
			t.Fatalf("facts = %+v, %v", got, err)
		}
	}
	if _, ok, err := s.DB.ConfigGet(onboarding.ConfigKey); err != nil || ok {
		t.Fatalf("read wrote marker: %v, %v", ok, err)
	}
}

func TestModuleSetupTools(t *testing.T) {
	// Sequential because this changes the daemon PATH.
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	client := setupClient(t, &onboarding.Service{})
	for _, found := range []bool{false, true} {
		got, err := client.SetupTools(t.Context())
		if err != nil || len(got.Tools) != 2 || got.Tools[0].Name != "git" || got.Tools[1].Name != "npx" || got.Tools[0].Found != found || got.Tools[0].Install == "" {
			t.Fatalf("tools = %+v, %v", got, err)
		}
		if len(got.Harnesses) != 4 || got.Harnesses[3].Name != "cursor" || got.Harnesses[3].Found != found || got.Harnesses[3].Install == "" {
			t.Fatalf("harnesses = %+v", got.Harnesses)
		}
		if found {
			break
		}
		for _, name := range []string{"git", "agent"} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestModuleSetupRegistrationAndRemoval(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	var adds atomic.Int32
	s := &onboarding.Service{Off: true, Source: t.TempDir()}
	s.Catalog = setupCatalogStub{
		add: func(ctx context.Context, name, source, ref string) (storeproto.Registration, error) {
			if name != "tariboy" || source != s.Source || ref != "" {
				t.Errorf("unexpected registration: %q, %q, %q", name, source, ref)
			}
			if adds.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-ctx.Done():
				return storeproto.Registration{}, ctx.Err()
			}
			return storeproto.Registration{Name: name, Source: source}, nil
		},
	}
	client := setupClient(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := client.SetupRegister(ctx)
		if err != nil || !got.Removed {
			t.Errorf("late completion = %+v, %v", got, err)
		}
	}()
	select {
	case <-started:
	case <-done:
		t.Fatal("registration never started")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := client.SetupCatalog(ctx, false); !modproto.IsModuleUnavailable(err) {
		t.Fatalf("quick read: %v", err)
	}
	if got, err := client.SetupFacts(ctx); err != nil || got.Marker != "" {
		t.Fatalf("facts while registering = %+v, %v", got, err)
	}
	if err := onboarding.MarkRemoved(s.DB, storeproto.Registration{Name: "custom", Source: s.Source}, s.Source); err != nil {
		t.Fatal(err)
	}
	close(release)
	<-done
	if got, err := client.SetupRegister(ctx); err != nil || !got.Removed || adds.Load() != 1 {
		t.Fatalf("register after removal = %+v, %v, adds %d", got, err, adds.Load())
	}
	if got, err := client.SetupFacts(ctx); err != nil || got.Marker != "removed" {
		t.Fatalf("marker = %+v, %v", got, err)
	}
	if got, err := client.SetupCatalog(ctx, true); err != nil || len(got.Registrations) != 1 || got.Registrations[0].Name != "custom" || got.Registrations[0].Source != "test" {
		t.Fatalf("setup read = %+v, %v", got, err)
	}
}

func TestModuleSetupExplicitRetry(t *testing.T) {
	t.Parallel()
	s := &onboarding.Service{Off: true, Source: t.TempDir()}
	s.Catalog = setupCatalogStub{add: func(_ context.Context, name, source, ref string) (storeproto.Registration, error) {
		return storeproto.Registration{Name: name, Source: source}, nil
	}}
	var builds atomic.Int32
	s.Build = func(_ context.Context, selector string) error {
		builds.Add(1)
		if selector != "custom/basic" {
			t.Errorf("selector = %q", selector)
		}
		return nil
	}
	client := setupClient(t, s)
	got, err := client.SetupRegister(t.Context())
	if err != nil || got.Name != "tariboy" || got.Removed {
		t.Fatalf("manual registration = %+v, %v", got, err)
	}
	if got, err := client.SetupFacts(t.Context()); err != nil || got.Marker != "registered" {
		t.Fatalf("marker = %+v, %v", got, err)
	}
	if err := client.SetupBuild(t.Context(), "custom"); err != nil {
		t.Fatal(err)
	}
	if err := client.SetupBuild(t.Context(), "bad/name"); err == nil {
		t.Fatal("invalid Store accepted")
	}
	if builds.Load() != 1 {
		t.Fatalf("builds = %d", builds.Load())
	}
}
