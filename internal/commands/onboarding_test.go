package commands

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/onboarding"
	"github.com/alekzonder/tariboy/internal/registry"
)

func init() { typedCallSets["onboarding"] = onboardingTypedCalls }

// onboardingCtx is a command context whose onboarding service registers a
// local directory as the default Store and builds nothing.
func onboardingCtx(t *testing.T) (*storeModule, string) {
	t.Helper()
	c := startStores(t, localCtx(t), nil, nil)
	source := t.TempDir()
	writeImageV2(t, filepath.Join(source, "images", "basic"), "1.0.0")
	c.Onboarding = &onboarding.Service{
		DB: c.Store, Catalog: c.catalog(t), Images: imageStore(c.Ctx), Source: source, Off: true,
		Build: func(context.Context, string) error { return nil },
	}
	return c, source
}

func onboardingTypedCalls(t *testing.T) (*registry.Ctx, []typedCall) {
	c, _ := onboardingCtx(t)
	return c.Ctx, []typedCall{
		{"GET", "/api/onboarding", "/api/onboarding", nil},
		{"GET", "/api/onboarding", "/api/onboarding?refresh=true", nil},
		{"POST", "/api/onboarding/retry", "/api/onboarding/retry", nil},
	}
}

func TestOnboardingCommandsRegisteredWithRoutes(t *testing.T) {
	t.Parallel()
	reg := BuildRegistry()
	for path, route := range map[string]registry.HTTPRoute{
		"onboarding.status": {Method: http.MethodGet, Path: "/api/onboarding"},
		"onboarding.retry":  {Method: http.MethodPost, Path: "/api/onboarding/retry"},
	} {
		command, ok := reg.Get(path)
		if !ok || command.HTTP == nil || *command.HTTP != route {
			t.Fatalf("%s = %#v, want route %#v", path, command.HTTP, route)
		}
	}
}

func TestOnboardingStatusReportsEveryPart(t *testing.T) {
	t.Parallel()
	c, source := onboardingCtx(t)
	if err := agent.NewStore(c.Store).Create(agent.Agent{Name: "a1", ImageRef: "bare:latest"}); err != nil {
		t.Fatal(err)
	}
	out, err := cmdHandler(t, "onboarding.status")(c.Ctx, registry.Params{"refresh": true})
	if err != nil {
		t.Fatal(err)
	}
	st := out.(OnboardingStatus)
	if st.DefaultStore.State != "failed" || !strings.Contains(st.DefaultStore.Error, "TARIBOY_ONBOARDING=off") || st.DefaultStore.Source != source {
		t.Fatalf("default_store = %#v", st.DefaultStore)
	}
	if st.StarterImage.State != "pending" || st.Agents != 1 || len(st.Harnesses) != 4 {
		t.Fatalf("status = %#v", st)
	}
	for _, h := range st.Harnesses {
		if h.Type == "stub" {
			t.Fatal("stub is reported as a harness")
		}
	}
	object := jsonObject(t, out)
	for _, key := range []string{"default_store", "starter_image", "harnesses", "agents"} {
		if _, ok := object[key]; !ok {
			t.Fatalf("status JSON lacks %s: %v", key, object)
		}
	}
}

func TestOnboardingRetryRunsTheRoutine(t *testing.T) {
	t.Parallel()
	c, _ := onboardingCtx(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Onboarding.Start(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(10 * time.Second)
	for {
		out, err := cmdHandler(t, "onboarding.retry")(c.Ctx, registry.Params{})
		if err != nil {
			t.Fatal(err)
		}
		if out.(OnboardingStatus).DefaultStore.State == "registered" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("retry never registered the Store: %#v", out)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOnboardingCommandsNeedTheDaemon(t *testing.T) {
	t.Parallel()
	c := localCtx(t)
	for _, path := range []string{"onboarding.status", "onboarding.retry"} {
		if _, err := cmdHandler(t, path)(c, registry.Params{}); !isCode(err, "no_onboarding") {
			t.Fatalf("%s error = %v, want no_onboarding", path, err)
		}
	}
}

func TestStoreRemoveMarksOnlyTheDefaultStoreRemoved(t *testing.T) {
	t.Parallel()
	c, source := onboardingCtx(t)
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	catalog := c.Onboarding.Catalog
	for name, src := range map[string]string{"team": other, onboarding.DefaultStoreName: source} {
		if _, err := catalog.Add(context.Background(), name, src, ""); err != nil {
			t.Fatal(err)
		}
	}
	key := func() string {
		v, _, err := c.Store.ConfigGet(onboarding.ConfigKey)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := c.call(t, "store.remove", registry.Params{"name": "team"}); err != nil {
		t.Fatal(err)
	}
	if got := key(); got != "" {
		t.Fatalf("key after removing team = %q", got)
	}
	if _, err := c.call(t, "store.remove", registry.Params{"name": onboarding.DefaultStoreName}); err != nil {
		t.Fatal(err)
	}
	if got := key(); got != onboarding.StateRemoved {
		t.Fatalf("key after removing tariboy = %q", got)
	}
}

func TestStoreRemoveDefaultAliasWithoutGit(t *testing.T) {
	// Sequential because the Git probe changes PATH.
	c, source := onboardingCtx(t)
	if _, err := c.Onboarding.Catalog.Add(t.Context(), "alias", source, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(source, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n: > \"$0.called\"\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	out, err := c.call(t, "store.remove", registry.Params{"name": "alias"})
	if err != nil || jsonObject(t, out)["removed"] != true {
		t.Fatalf("remove alias = %#v, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(bin, "git.called")); !os.IsNotExist(err) {
		t.Errorf("unexpected Git probe during removal: %v", err)
	}
	restarted := &onboarding.Service{
		DB: c.Store, Catalog: c.Onboarding.Catalog, Images: imageStore(c.Ctx), Source: source, Build: c.Onboarding.Build,
	}
	restarted.Run(t.Context())
	if st := restarted.Status(t.Context(), false); st.DefaultStore.State != onboarding.StateRemoved {
		t.Fatalf("default Store after restart = %#v", st.DefaultStore)
	}
}

func TestStoreRemoveIgnoredDeleteDoesNotMarkRemoved(t *testing.T) {
	t.Parallel()
	c, source := onboardingCtx(t)
	catalog := c.Onboarding.Catalog
	if _, err := catalog.Add(t.Context(), "alias", source, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.catalog(t).DB.Exec(`CREATE TRIGGER keep_store BEFORE DELETE ON image_stores
		BEGIN SELECT RAISE(IGNORE); END`); err != nil {
		t.Fatal(err)
	}
	if out, err := c.call(t, "store.remove", registry.Params{"name": "alias"}); err == nil || out != nil {
		t.Errorf("ignored deletion reported success: %#v, %v", out, err)
	}
	if got, ok, err := c.Store.ConfigGet(onboarding.ConfigKey); err != nil || ok {
		t.Errorf("marker after ignored deletion = %q, %v, %v", got, ok, err)
	}
	if list, err := catalog.Registrations(t.Context()); err != nil || len(list) != 1 || list[0].Name != "alias" {
		t.Fatalf("registrations = %#v, %v", list, err)
	}
}

func TestStoreRemoveReportsFailedMarkerWrite(t *testing.T) {
	t.Parallel()
	c, source := onboardingCtx(t)
	catalog := c.Onboarding.Catalog
	if _, err := catalog.Add(t.Context(), "alias", source, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Store.DB.Exec(`CREATE TRIGGER reject_marker BEFORE INSERT ON daemon_config
		BEGIN SELECT RAISE(ABORT, 'marker failed'); END`); err != nil {
		t.Fatal(err)
	}
	out, err := c.call(t, "store.remove", registry.Params{"name": "alias"})
	if out != nil || !isCode(err, "internal") || strings.Contains(err.Error(), "marker failed") {
		t.Fatalf("remove alias = %#v, %v", out, err)
	}
	if list, err := catalog.Registrations(t.Context()); err != nil || len(list) != 0 {
		t.Fatalf("registrations = %#v, %v", list, err)
	}
}

func TestOnboardingCommandReadsUseRequestContext(t *testing.T) {
	t.Parallel()
	c, _ := onboardingCtx(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, cmd := range []registry.Command{onboardingStatus(), onboardingRetry()} {
		out, err := registry.Call(c.Ctx, ctx, cmd, nil)
		if err != nil {
			t.Fatal(err)
		}
		st := out.(OnboardingStatus)
		if !strings.Contains(st.DefaultStore.Error, context.Canceled.Error()) || len(st.Harnesses) != 4 || st.StarterImage.State == "" {
			t.Errorf("%s on cancellation = %+v", cmd.Path, st)
		}
	}
}
