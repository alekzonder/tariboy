package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/testutil"
)

// Keep the Tasks-only directory immutable. Each fixture adds Stores just to
// its own executable directory.
var storesBinary = sync.OnceValues(func() (string, error) {
	if tasksBuildDirErr != nil {
		return "", tasksBuildDirErr
	}
	dir, err := os.MkdirTemp(os.Getenv("HOME"), "stores-bin-")
	if err != nil {
		return "", err
	}
	return dir, testutil.BuildStoresAndCompose(tasksBuildDir, dir)
})

func installStoresBinary(t *testing.T, dir string) {
	t.Helper()
	bins, err := storesBinary()
	if err != nil {
		t.Fatal(err)
	}
	const name = "tariboy-module-stores"
	if err := os.Link(filepath.Join(bins, name), filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

// Sequential because the daemon and the local installer use the process PATH.
func TestComposeRegistersDefaultStoreAndBuildsBasic(t *testing.T) {
	bin, base, source := t.TempDir(), testutil.ShortDir(t), t.TempDir()
	installStoresBinary(t, bin)
	installComposeBinary(t, bin)
	storetest.Seed(t, paths.New(base).DB())
	callbackImageSource(t, filepath.Join(source, "images", "basic"), "image_version: 1.0.0\n")
	if err := os.WriteFile(filepath.Join(source, "skills-lock.json"), []byte(`{"skills":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Hold the build so we can query status while Stores owns the source.
	const installer = "#!/bin/sh\necho started >> starts\nwhile [ ! -f release ]; do sleep 0.05; done\n"
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte(installer), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	opts := Options{Onboarding: "on", onboardingSource: source}
	d := startTasksAtReady(t, base, bin, opts)
	if !testutil.WaitFor(10*time.Second, func() bool {
		_, err := os.Stat(filepath.Join(source, "starts"))
		return err == nil
	}) {
		t.Fatal(workflowRequest(t, d.p.Socket(), "GET", "/api/onboarding", ""))
	}
	status := workflowRequest(t, d.p.Socket(), "GET", "/api/onboarding", "")
	if !strings.Contains(status, `"state":"registered"`) || !strings.Contains(status, `"state":"building"`) {
		t.Fatal(status)
	}
	if err := os.WriteFile(filepath.Join(source, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitAnswer(t, d.p.Socket(), "GET", "/api/onboarding", 200, `"state":"ready"`)
	images := &image.Store{Dir: d.p.ImagesDir()}
	if !images.Exists(image.Ref{Name: "basic", Tag: "latest"}) {
		t.Fatal("starter image missing")
	}
	d.stop()
	d = startTasksAtReady(t, base, bin, opts)
	waitAnswer(t, d.p.Socket(), "GET", "/api/onboarding", 200, `"state":"skipped"`)
	waitAnswer(t, d.p.Socket(), "GET", "/api/stores", 200, source)
	if data, err := os.ReadFile(filepath.Join(source, "starts")); err != nil || string(data) != "started\n" {
		t.Fatalf("installer attempts: %q, %v", data, err)
	}
}

// Sequential because each restart isolates the daemon environment.
func TestStoreProviderLifecycle(t *testing.T) {
	bin, base, source := t.TempDir(), newModuleBase(t), t.TempDir()
	installStoresBinary(t, bin)
	installComposeBinary(t, bin)
	opts := Options{Onboarding: "off", onboardingSource: source}
	d := startTasksAtReady(t, base, bin, opts)
	sock := d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/stores", 200, "[]")
	waitAnswer(t, sock, "GET", "/api/onboarding", 200, "automatic setup is turned off")
	metadata := waitAnswer(t, sock, "GET", "/api/plugins/stores", 200, `"state":"running"`)
	if !strings.Contains(metadata, `"name":"stores"`) {
		t.Fatal(metadata)
	}
	workflowRequest(t, sock, "POST", "/api/stores", fmt.Sprintf(`{"name":"alias","source":%q}`, source))
	db := filepath.Join(d.p.PluginsDir(), "stores", "workdir", "stores.db")
	first, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	res := runMaintenance(t, sock)
	if matches, err := filepath.Glob(filepath.Join(filepath.Dir(res.Backup), "modules", "stores-*", "stores.db")); res.Error != "" || err != nil || len(matches) != 1 {
		t.Fatalf("nightly = %+v, snapshots = %v, %v", res, matches, err)
	}
	d.stop()
	// An installed provider with a missing executable keeps its routes.
	d = startTasksAtReady(t, base, t.TempDir(), opts)
	sock = d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/stores", 503, "module_unavailable")
	const export = "/api/images/basic:latest/export"
	waitAnswer(t, sock, "GET", export, 503, "module_unavailable")
	workflowRequest(t, sock, "POST", "/api/plugins/stores/disable", "")
	waitAnswer(t, sock, "GET", "/api/stores", 404, "not_found")
	waitAnswer(t, sock, "GET", export, 404, "not_found")
	d.stop()

	opts.Onboarding = "on"
	d = startTasksAtReady(t, base, bin, opts)
	sock = d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/stores", 404, "not_found")
	waitAnswer(t, sock, "GET", "/api/onboarding", 200, "module stores is unavailable")
	workflowRequest(t, sock, "POST", "/api/plugins/stores/enable", "")
	waitAnswer(t, sock, "GET", "/api/stores", 200, source)
	if current, err := os.Stat(db); err != nil || !os.SameFile(first, current) {
		t.Fatalf("replaced Stores database: %v", err)
	}
	workflowRequest(t, sock, "DELETE", "/api/stores/alias", "")
	d.stop()

	d = startTasksAtReady(t, base, bin, opts)
	sock = d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/onboarding", 200, `"state":"removed"`)
	waitAnswer(t, sock, "GET", "/api/stores", 200, "[]")
	workflowRequest(t, sock, "DELETE", "/api/plugins/stores?force=true", "")
	waitAnswer(t, sock, "GET", "/api/stores", 404, "not_found")
	d.stop()
	d = startTasksAtReady(t, base, bin, opts)
	waitAnswer(t, d.p.Socket(), "GET", "/api/stores", 404, "not_found")
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatalf("removed module kept database: %v", err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("removed external source: %v", err)
	}
}

// Sequential because the daemon changes PATH.
func TestStoresMissingAllowsDirectoryBuild(t *testing.T) {
	source := t.TempDir()
	callbackImageSource(t, source, "image_version: 1.2.3\n")
	bin := t.TempDir()
	installComposeBinary(t, bin)
	d := startTasksAtReady(t, newModuleBase(t), bin, Options{Onboarding: "on", onboardingSource: source})
	sock := d.p.Socket()
	waitAnswer(t, sock, "GET", "/api/stores", 404, "not_found")
	status := waitAnswer(t, sock, "GET", "/api/onboarding", 200, "module stores is unavailable")
	if !strings.Contains(status, `"harnesses":[{`) || !strings.Contains(status, `"agents":0`) {
		t.Fatal(status)
	}
	body := workflowRequest(t, sock, "POST", "/api/images/build", fmt.Sprintf(`{"name":"local","path":%q,"wait":true}`, source))
	if !strings.Contains(body, `"status":"succeeded"`) {
		t.Fatal(body)
	}
}

func TestOnboardingModeFollowsOptionThenEnvironment(t *testing.T) {
	// IsolateEnv sets TARIBOY_ONBOARDING=off for every daemon test.
	if !onboardingOff(Options{}) || onboardingOff(Options{Onboarding: "on"}) || !onboardingOff(Options{Onboarding: "off"}) {
		t.Fatal("onboarding mode ignores the option or the environment")
	}
}
