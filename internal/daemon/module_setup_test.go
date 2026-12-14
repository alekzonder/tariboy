package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/gateway"
	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/onboarding"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Keep activation under test control and use the real private Store callbacks.
func setupModule(t *testing.T, wrap func(http.Handler) http.Handler) (*onboarding.Service, *gateway.Gateway, func()) {
	t.Helper()
	_, mg, client := storeCallbackClient(t, false)
	s := mg.cctx.Onboarding
	s.Source = t.TempDir()
	s.Off = false
	s.Build = func(context.Context, string) error { t.Error("unexpected build"); return nil }
	m := stores.New("1.2.3", t.TempDir())
	env := modkit.Env{Core: client, Workdir: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, env) }()
	select {
	case <-m.Ready():
	case err := <-done:
		cancel()
		t.Fatalf("module start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	handler := m.Handler()
	if wrap != nil {
		handler = wrap(handler)
	}
	backend := gateway.NewHandlerBackend(func(string) (http.Handler, bool) { return handler, true })
	g := gateway.New(registry.New(), backend, func() string { return "operator" }, nil, nil)
	mf, err := plugins.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	s.Catalog = moduleSetupCatalog{g}
	return s, g, func() {
		if err := g.Activate(mf); err != nil {
			t.Fatal(err)
		}
	}
}

func startSetup(t *testing.T, s *onboarding.Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Start(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func TestStoreSetupActivation(t *testing.T) {
	s, g, activate := setupModule(t, nil)
	s.CatalogStartupWait = 2 * time.Second
	built := make(chan string, 2)
	s.Build = func(_ context.Context, selector string) error { built <- selector; return nil }
	startSetup(t, s)
	ctx := t.Context()
	if !testutil.WaitFor(time.Second, func() bool { return s.Status(ctx, false).DefaultStore.State == onboarding.StatePending }) {
		t.Fatal("no pending status before activation")
	}
	if got := s.Retry(ctx); got.DefaultStore.State != onboarding.StatePending {
		t.Fatalf("retry while waiting: %+v", got)
	}
	activate()
	select {
	case got := <-built:
		if got != "tariboy/basic" {
			t.Fatal(got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no automatic build")
	}
	list, err := s.Catalog.Registrations(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "tariboy" || list[0].Source != s.Source || list[0].Path != "" {
		t.Fatalf("registrations = %+v, %v", list, err)
	}
	g.Deactivate("stores")
	st := s.Status(ctx, false)
	if st.DefaultStore.Error != "module stores is unavailable" || st.StarterImage.State == "" || len(st.Harnesses) != 4 {
		t.Fatalf("provider loss: %+v", st)
	}
}

func TestStoreSetupUnavailableAndRetry(t *testing.T) {
	s, _, activate := setupModule(t, nil)
	// An absent provider gets no readiness wait.
	ctx := t.Context()
	s.Run(ctx)
	if got := s.Status(ctx, false); got.DefaultStore.Error != "module stores is unavailable" {
		t.Fatalf("missing provider: %+v", got)
	}

	s.CatalogStartupWait = 150 * time.Millisecond
	built := make(chan error, 1)
	s.Build = func(ctx context.Context, _ string) error { built <- ctx.Err(); return nil }
	startSetup(t, s)
	for _, state := range []string{onboarding.StatePending, onboarding.StateFailed} {
		if !testutil.WaitFor(time.Second, func() bool { return s.Status(ctx, false).DefaultStore.State == state }) {
			t.Fatalf("missed startup state %s", state)
		}
	}
	activate()
	request, cancel := context.WithCancel(ctx)
	cancel()
	if got := s.Retry(request); !strings.Contains(got.DefaultStore.Error, "canceled") {
		t.Fatalf("cancelled retry: %+v", got)
	}
	select {
	case err := <-built:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not survive cancelled operator")
	}
}

func TestStoreSetupOrderedGitRead(t *testing.T) {
	s, g, activate := setupModule(t, nil)
	activate()
	ctx := t.Context()
	if _, err := s.Catalog.Add(ctx, "bad", filepath.Join(s.Source, "missing"), ""); err == nil {
		t.Fatal("expected add failure")
	}
	for _, name := range []string{"z", "a"} {
		if _, err := s.Catalog.Add(ctx, name, s.Source, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(s.Source, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n: > \"$0.called\"\nsleep 0.05\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	g.ServiceTimeout = 20 * time.Millisecond
	built := make(chan string, 1)
	s.Build = func(_ context.Context, sel string) error { built <- sel; return nil }
	startSetup(t, s)
	if !testutil.WaitFor(time.Second, func() bool { _, err := os.Stat(filepath.Join(bin, "git.called")); return err == nil }) {
		t.Fatal("setup skipped Git")
	}
	if got := s.Status(ctx, false); got.DefaultStore.State != onboarding.StateRegistered {
		t.Fatalf("status during Git: %+v", got)
	}
	select {
	case sel := <-built:
		if sel != "a/basic" {
			t.Fatalf("selected %s", sel)
		}
	case <-time.After(time.Second):
		t.Fatal("missing ordered setup")
	}
}

func TestStoreSetupRemovalWhileAdding(t *testing.T) {
	for _, lost := range []bool{false, true} {
		added, release := make(chan struct{}, 1), make(chan struct{})
		var calls atomic.Int32
		s, g, activate := setupModule(t, func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/services/catalog.add" {
					next.ServeHTTP(w, r)
					return
				}
				calls.Add(1)
				rec := httptest.NewRecorder()
				next.ServeHTTP(rec, r)
				added <- struct{}{}
				select {
				case <-r.Context().Done():
					return
				case <-release:
				}
				if !lost {
					w.WriteHeader(rec.Code)
					_, _ = w.Write(rec.Body.Bytes())
				}
			})
		})
		activate()
		done := make(chan struct{})
		go func() { s.Run(t.Context()); close(done) }()
		select {
		case <-added:
		case <-time.After(time.Second):
			t.Fatal("no registration")
		}
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, httptest.NewRequest("DELETE", "/api/stores/tariboy", nil))
		close(release)
		<-done
		if rec.Code != 200 || calls.Load() != 1 {
			t.Fatalf("remove: %d %s, adds %d", rec.Code, rec.Body, calls.Load())
		}
		restarted := &onboarding.Service{DB: s.DB, Catalog: s.Catalog, Images: s.Images, Source: s.Source, Build: s.Build}
		restarted.Run(t.Context())
		if got := restarted.Status(t.Context(), false); got.DefaultStore.State != onboarding.StateRemoved || calls.Load() != 1 {
			t.Fatalf("restart: %+v, adds %d", got, calls.Load())
		}
	}
}
