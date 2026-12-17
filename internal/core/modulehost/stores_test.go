package modulehost

import (
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestSupervisedStoresOperatorDeadlines(t *testing.T) {
	t.Parallel()
	m, err := StoresManifest("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if m.State.OperatorDeadlines != nil || len(m.API.Commands) != 7 || len(m.API.RawRoutes) != 3 {
		t.Fatal("unexpected Stores manifest")
	}
	want := map[string]modproto.OperatorDeadline{}
	for _, cmd := range m.API.Commands {
		want[cmd.HTTP.Method+" "+cmd.HTTP.Path] = modproto.DeadlineCaller
	}
	for _, rt := range m.API.RawRoutes {
		want[rt.Method+" "+rt.Path] = modproto.DeadlineCaller
	}
	p := supervisedModule{source: BundledModule{Manifest: m}, provider: bundled.Stores("")}
	for range 2 {
		got := p.manifest().State.OperatorDeadlines
		if !maps.Equal(got, want) {
			t.Fatalf("deadlines = %v, want %v", got, want)
		}
		clear(got)
	}
}

func TestStoresAgentActivation(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"parent", "withdraw"} {
		t.Run(reason, func(t *testing.T) {
			h, rp, activate := storeSourceHost(t)
			if err := activate(true); err != nil {
				t.Fatal(err)
			}
			_, life, release, ok := h.AgentSocket("stores")
			if !ok || release == nil {
				t.Fatal("not admitted")
			}

			id := resolveLiveToken(t, h.cfg.Tokens, rp.token)
			drained := make(chan error, 1)
			if reason == "parent" {
				h.rootCancel()
			} else {
				go func() { drained <- activate(false) }()
			}
			select {
			case <-life.Done():
			case <-time.After(time.Second):
				release()
				t.Fatal("activation not canceled before drain")
			}
			if !h.HasActiveTools(id) {
				t.Fatal("lost guarded callback")
			}
			if _, _, extra, ok := h.AgentSocket("stores"); ok || extra != nil {
				t.Fatal("admitted on cancelled activation")
			}
			release()
			if h.HasActiveTools(id) {
				t.Fatal("rejected admission counted")
			}
			if reason == "parent" {
				if err := activate(false); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err := <-drained; err != nil {
				t.Fatal(err)
			}
			rp.token = storeSourceToken(t, h)
			if err := activate(true); err != nil {
				t.Fatal(err)
			}
			defer activate(false)
			if h.HasActiveTools(resolveLiveToken(t, h.cfg.Tokens, rp.token)) {
				t.Fatal("replacement inherited tool")
			}
			_, next, nextRelease, ok := h.AgentSocket("stores")
			if !ok || next == life || next.Err() != nil || h.HasActiveTools(id) {
				t.Fatal("stale activation")
			}
			nextRelease()
		})
	}
}

type storesRunner struct {
	t   *testing.T
	dir string
}

func (r storesRunner) Start(spec SpawnSpec, log io.Writer) (ProcHandle, error) {
	if !hasEnv(spec.Env, "TARIBOY_STORES_MODULES_DIR="+r.dir) {
		r.t.Errorf("Stores did not receive installed modules directory %s", r.dir)
	}
	return NewExecRunner().Start(spec, log)
}

func TestSupervisedStoresSibling(t *testing.T) {
	t.Parallel()
	m, err := StoresManifest(version.Version)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, m.Exec)
	build := exec.Command("go", "build", "-o", path, "../../../cmd/tariboy-module-stores")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Stores: %v\n%s", err, out)
	}
	for _, arg := range []string{"version", "--version"} {
		cmd := exec.Command(path, arg)
		cmd.Dir, cmd.Env = dir, []string{}
		if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != version.Version {
			t.Fatalf("%s: %s, %v", arg, out, err)
		}
	}
	src := BundledModule{Manifest: m, Executable: path}
	for _, field := range []string{"version", "description"} {
		bad := src
		if field == "version" {
			bad.Manifest.Version = "0.0.0-other"
		} else {
			bad.Manifest.Description = "different"
		}
		h := moduleHost(t, nil)
		if enabled, err := h.prepareProvider(t.Context(), bad, "", bundled.Stores("")); err != nil || enabled {
			t.Fatalf("%s mismatch: enabled = %v, %v", field, enabled, err)
		}
	}
	var provider bundled.Provider
	h := moduleHost(t, func(c *HostConfig) {
		r := storesRunner{t, c.ModulesDir}
		c.Runner = r
		provider = bundled.Stores(r.dir)
	})
	if enabled, err := h.prepareProvider(t.Context(), src, filepath.Join(dir, "core.sock"), provider); err != nil || !enabled {
		t.Fatalf("Stores enabled = %v, %v", enabled, err)
	}
	if _, err := h.prepareProvider(t.Context(), src, "", provider); err == nil {
		t.Fatal("duplicate Stores preparation accepted")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("inspection touched sibling directory: %v, %v", entries, err)
	}
	checkInstalledStores(t, h, m)
}

func checkInstalledStores(t *testing.T, h *Host, m Manifest) {
	t.Helper()
	installed, err := LoadManifest(h.versionDir(m.Name, m.Version))
	if err != nil || !sameManifest(m, installed) || installed.State.OperatorDeadlines != nil {
		t.Fatalf("unexpected installed Stores declaration: %v", err)
	}
	if !maps.Equal(h.serving[m.Name].manifest.State.OperatorDeadlines, bundled.StoresOperatorDeadlines()) {
		t.Fatal("missing Stores deadlines")
	}
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := waitSupervised(t, h, m.Name)
	if !slices.Equal(id.Permissions, m.Permissions) || !id.CanUsePrivate(modproto.PermStoresCallbacks) || !id.CanUsePrivate(modproto.PermImagesPortable) {
		t.Fatalf("unexpected grants: %v", id.Permissions)
	}
	if _, err := h.Disable(m.Name); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Enable(m.Name); err != nil {
		t.Fatal(err)
	}
	if waitSupervised(t, h, m.Name).Lifetime() == id.Lifetime() {
		t.Fatal("re-enabled Stores inherited old identity")
	}
}

func TestStoresImageCreatorOwnership(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"stores", "other"} {
		m := Manifest{Name: name, ProtocolVersion: modproto.ProtocolV2, Capabilities: []string{"image-creator"}}
		wantPermissionDenied(t, CheckPermissions(m, false), "image-creator")
		wantPermissionDenied(t, CheckPermissions(m, true), "image-creator")
		m.Capabilities = []string{"other"}
		for _, path := range []string{"/tools/image/build", "/tools/image/{verb}"} {
			m.API.AgentRoutes = []modproto.AgentRoute{{Method: "POST", Path: path, Capability: "other"}}
			wantPermissionDenied(t, CheckPermissions(m, true), "/tools/image/build")
		}
		m.API.AgentRoutes[0].Path = "/tools/image/show"
		if err := CheckPermissions(m, false); err != nil {
			t.Fatal(err)
		}
	}
}
