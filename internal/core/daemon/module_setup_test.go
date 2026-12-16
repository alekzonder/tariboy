package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/gateway"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/modules/compose"
	"github.com/alekzonder/tariboy/internal/modules/stores"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Keep activation under test control and use the real private Store callbacks.
func setupModule(t *testing.T, wrap func(http.Handler) http.Handler) (*onboarding.Host, *gateway.Gateway, func()) {
	t.Helper()
	return setupCatalogModule(t, wrap, true)
}

func setupCatalogModule(t *testing.T, wrap func(http.Handler) http.Handler, trusted bool) (*onboarding.Host, *gateway.Gateway, func()) {
	t.Helper()
	_, mg, client := storeCallbackClient(t, false)
	s := mg.setup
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
	g := gateway.New(dispatch.New(), backend, func() string { return "operator" }, nil, nil)
	mf, err := modulehost.ManifestOf(m.FullManifest())
	if err != nil {
		t.Fatal(err)
	}
	mf.State.TrustedService, mf.State.ServiceLife = trusted, make(chan struct{})
	s.Catalog = moduleSetupCatalog{g}
	return s, g, func() {
		if err := g.Activate(mf); err != nil {
			t.Fatal(err)
		}
	}
}

// Exercise Compose with real module API calls on a private socket.
func startSetup(t *testing.T, s *onboarding.Host) func(context.Context, bool) compose.OnboardingStatus {
	t.Helper()
	core := moduleapitest.NewComposeClient(t, moduleapi.Config{
		Agents:  moduleapi.NewStoreReader(agent.NewStore(s.DB)),
		Private: bundled.PrivateHandlers{Setup: &moduleSetupCallbacks{host: s}},
	})
	m := compose.New("1.2.3")
	env := modkit.Env{Core: core, Workdir: t.TempDir()}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.Start(ctx, env) }()
	select {
	case <-m.Ready():
	case err := <-done:
		cancel()
		t.Fatalf("Compose stopped: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return func(ctx context.Context, retry bool) compose.OnboardingStatus {
		t.Helper()
		path := "onboarding.status"
		if retry {
			path = "onboarding.retry"
		}
		for _, cmd := range m.Commands {
			if cmd.Path == path {
				out, err := cmd.Handler(ctx, modkit.Request{})
				if err != nil && ctx.Err() == nil {
					t.Fatal(err)
				}
				st, _ := out.(compose.OnboardingStatus)
				return st
			}
		}
		t.Fatalf("no %s handler", path)
		return compose.OnboardingStatus{}
	}
}

func TestStoreSetupActivation(t *testing.T) {
	s, g, activate := setupModule(t, nil)
	s.CatalogStartupWait = 2 * time.Second
	built := make(chan string, 2)
	s.Build = func(_ context.Context, selector string) error { built <- selector; return nil }
	status := startSetup(t, s)
	ctx := t.Context()
	if !testutil.WaitFor(time.Second, func() bool { return status(ctx, false).DefaultStore.State == "pending" }) {
		t.Fatal("no pending status before activation")
	}
	if got := status(ctx, true); got.DefaultStore.State != "pending" {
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
	st := status(ctx, false)
	if st.DefaultStore.Error != "module stores is unavailable" || st.StarterImage.State == "" || len(st.Harnesses) != 4 {
		t.Fatalf("provider loss: %+v", st)
	}
}

func TestStoreSetupUnavailableAndRetry(t *testing.T) {
	s, _, activate := setupModule(t, nil)
	ctx := t.Context()
	s.CatalogStartupWait = 150 * time.Millisecond
	built := make(chan error, 1)
	s.Build = func(ctx context.Context, _ string) error { built <- ctx.Err(); return nil }
	status := startSetup(t, s)
	for _, state := range []string{"pending", onboarding.StateFailed} {
		if !testutil.WaitFor(time.Second, func() bool { return status(ctx, false).DefaultStore.State == state }) {
			t.Fatalf("missed startup state %s", state)
		}
	}
	activate()
	request, cancel := context.WithCancel(ctx)
	cancel()
	status(request, true)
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
	status := startSetup(t, s)
	if !testutil.WaitFor(time.Second, func() bool { _, err := os.Stat(filepath.Join(bin, "git.called")); return err == nil }) {
		t.Fatal("setup skipped Git")
	}
	if got := status(ctx, false); got.DefaultStore.State != onboarding.StateRegistered {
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
	if got, _, err := s.DB.ConfigGet(onboarding.ConfigKey); err != nil || got != onboarding.StateRegistered {
		t.Fatalf("existing alias marker = %q, %v", got, err)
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
		go func() { _, _, _ = s.RegisterDefault(t.Context()); close(done) }()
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
		status := startSetup(t, s)
		if got := status(t.Context(), false); got.DefaultStore.State != onboarding.StateRemoved || calls.Load() != 1 {
			t.Fatalf("restart: %+v, adds %d", got, calls.Load())
		}
	}
}

func TestStoreSetupRequiresVerifiedProvider(t *testing.T) {
	s, _, activate := setupCatalogModule(t, func(http.Handler) http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Error("untrusted catalog contacted")
		})
	}, false)
	activate()
	_, err := s.Catalog.List(t.Context())
	if !modproto.IsModuleUnavailable(err) {
		t.Errorf("setup read = %v", err)
	}
	_, err = s.Catalog.Registrations(t.Context())
	if !modproto.IsModuleUnavailable(err) {
		t.Errorf("status read = %v", err)
	}
	_, err = s.Catalog.Add(t.Context(), "x", s.Source, "")
	if !modproto.IsModuleUnavailable(err) {
		t.Errorf("add = %v", err)
	}
}

func TestStoreSetupWithdrawalDuringReply(t *testing.T) {
	var g *gateway.Gateway
	s, g, activate := setupModule(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			g.Deactivate("stores")
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
		})
	})
	activate()
	added, err := s.Catalog.Add(t.Context(), "x", s.Source, "")
	if err != nil || added.Name != "x" {
		t.Fatalf("confirmed registration lost: %+v, %v", added, err)
	}
	activate()
	if rows, err := s.Catalog.List(t.Context()); !modproto.IsModuleUnavailable(err) || rows != nil {
		t.Fatalf("stale rows = %+v, %v", rows, err)
	}
}
