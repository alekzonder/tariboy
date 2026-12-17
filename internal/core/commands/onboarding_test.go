package commands

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/onboarding"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func onboardingCtx(t *testing.T) (*storeModule, string) {
	t.Helper()
	source := t.TempDir()
	writeImageV2(t, filepath.Join(source, "images", "basic"), "1.0.0")
	return startStoresWithSource(t, localCtx(t), nil, nil, source), source
}

func TestStoreRemoveMarksOnlyTheDefaultStoreRemoved(t *testing.T) {
	t.Parallel()
	c, source := onboardingCtx(t)
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "images"), 0o700); err != nil {
		t.Fatal(err)
	}
	catalog := c.catalog(t)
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
	if _, err := c.catalog(t).Add(t.Context(), "alias", source, ""); err != nil {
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
	if marker, _, err := c.Store.ConfigGet(onboarding.ConfigKey); err != nil || marker != onboarding.StateRemoved {
		t.Fatalf("marker after alias removal = %q, %v", marker, err)
	}

}

func TestStoreRemoveIgnoredDeleteDoesNotMarkRemoved(t *testing.T) {
	t.Parallel()
	c, source := onboardingCtx(t)
	catalog := c.catalog(t)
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
	catalog := c.catalog(t)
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
