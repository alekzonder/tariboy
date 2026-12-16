package modulehost

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// isRunning reports whether name holds a life in the host.
func isRunning(h *Host, name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.running[name]
	return ok
}

// reopenHost is a second host over the same store and modules directory: the
// state a daemon restart sees.
func reopenHost(t *testing.T, h *Host) *Host {
	t.Helper()
	again := NewHost(h.cfg)
	t.Cleanup(again.StopAll)
	return again
}

// writeModuleSource writes an installable protocol 2 package with manifest.
func writeModuleSource(t *testing.T, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// bundledTelegram writes a bundled executable for the telegram manifest and
// returns both.
func bundledTelegram(t *testing.T, version string) (string, Manifest) {
	t.Helper()
	manifest := Manifest{
		Name: "telegram", Version: version, ProtocolVersion: ProtocolVersion,
		Types: []string{"tool"}, Exec: "tariboy-module-telegram",
	}
	executable := filepath.Join(t.TempDir(), manifest.Exec)
	if err := os.WriteFile(executable, []byte("telegram "+version), 0o700); err != nil {
		t.Fatal(err)
	}
	return executable, manifest
}

func wantUserError(t *testing.T, err error, code string, status int) api.UserError {
	t.Helper()
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != code || ue.Status != status {
		t.Fatalf("error = %#v, want UserError %s %d", err, code, status)
	}
	return ue
}

func markerExists(t *testing.T, h *Host, name string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(h.dir(name), disabledMarkerFile))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestDisableSurvivesHostRestartAndEnableStartsAgain(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if _, err := h.Install(writeInstallSource(t, "echo", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	view, err := h.Disable("echo")
	if err != nil {
		t.Fatal(err)
	}
	if view["enabled"] != false || isRunning(h, "echo") || !markerExists(t, h, "echo") {
		t.Fatalf("after disable view=%v running=%v marker=%v", view, isRunning(h, "echo"), markerExists(t, h, "echo"))
	}
	h.StopAll()

	again := reopenHost(t, h)
	if err := again.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if isRunning(again, "echo") {
		t.Fatal("a disabled module started after a host restart")
	}
	if rec, _, _ := ps.Get("echo"); rec.Enabled {
		t.Fatalf("record re-enabled after restart: %+v", rec)
	}

	view, err = again.Enable("echo")
	if err != nil {
		t.Fatal(err)
	}
	if view["enabled"] != true || !isRunning(again, "echo") || markerExists(t, again, "echo") {
		t.Fatalf("after enable view=%v running=%v marker=%v", view, isRunning(again, "echo"), markerExists(t, again, "echo"))
	}
}

// The database is the source of truth: at host start a marker that disagrees
// with the enabled column is rewritten to match it.
func TestStartAllRewritesDisabledMarkerFromDatabase(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	for _, name := range []string{"on", "off"} {
		if _, err := h.Install(writeInstallSource(t, name, "1.0.0")); err != nil {
			t.Fatal(err)
		}
	}
	h.StopAll()
	if err := ps.SetEnabled("off", false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.dir("on"), disabledMarkerFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	again := reopenHost(t, h)
	if err := again.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if markerExists(t, again, "on") || !markerExists(t, again, "off") {
		t.Fatalf("markers on=%v off=%v, want false true", markerExists(t, again, "on"), markerExists(t, again, "off"))
	}
	if !isRunning(again, "on") || isRunning(again, "off") {
		t.Fatalf("running on=%v off=%v", isRunning(again, "on"), isRunning(again, "off"))
	}
}

func TestEnableAndDisableUnknownModuleAreNotFound(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if _, err := h.Enable("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Enable ghost = %v, want ErrNotFound", err)
	}
	if _, err := h.Disable("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Disable ghost = %v, want ErrNotFound", err)
	}
	if _, err := h.Enable("../x"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("Enable ../x = %v, want ErrInvalidName", err)
	}
}

// Behaviour change of the core and modules design: a daemon start used to
// re-enable the bundled Telegram module; a disabled record now stays disabled.
func TestEnsureBundledKeepsDisabledRecordDisabled(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	executable, manifest := bundledTelegram(t, "1.0.0")
	h.RegisterBundled(executable, manifest)
	if _, err := h.EnsureBundled(executable, manifest); err != nil {
		t.Fatal(err)
	}
	if rec, _, _ := ps.Get("telegram"); !rec.Bundled || !rec.Enabled {
		t.Fatalf("bundled record = %+v", rec)
	}
	if _, err := h.Disable("telegram"); err != nil {
		t.Fatal(err)
	}
	h.StopAll()

	again := reopenHost(t, h)
	if err := again.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	executable, manifest = bundledTelegram(t, "2.0.0")
	again.RegisterBundled(executable, manifest)
	installed, err := again.EnsureBundled(executable, manifest)
	if err != nil || !installed {
		t.Fatalf("EnsureBundled installed=%v err=%v", installed, err)
	}
	rec, _, _ := ps.Get("telegram")
	if rec.Enabled || !rec.Bundled || rec.Version != "2.0.0" {
		t.Fatalf("record after EnsureBundled = %+v, want disabled bundled 2.0.0", rec)
	}
	if isRunning(again, "telegram") {
		t.Fatal("EnsureBundled started a disabled module")
	}
	if !markerExists(t, again, "telegram") {
		t.Fatal("disabled marker missing after EnsureBundled")
	}
	if _, err := os.Stat(filepath.Join(again.versionDir("telegram", "2.0.0"), manifest.Exec)); err != nil {
		t.Fatalf("new version files not installed: %v", err)
	}
}

func TestRemoveBundledTombstonesAndEnableReinstalls(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	executable, manifest := bundledTelegram(t, "1.0.0")
	h.RegisterBundled(executable, manifest)
	if _, err := h.EnsureBundled(executable, manifest); err != nil {
		t.Fatal(err)
	}
	if err := h.Remove("telegram"); err != nil {
		t.Fatal(err)
	}
	if ok, err := ps.HasTombstone("telegram"); err != nil || !ok {
		t.Fatalf("tombstone = %v err=%v", ok, err)
	}
	installed, err := h.EnsureBundled(executable, manifest)
	if err != nil || installed {
		t.Fatalf("EnsureBundled of a removed module installed=%v err=%v", installed, err)
	}
	if _, ok, _ := ps.Get("telegram"); ok {
		t.Fatal("EnsureBundled reinstalled a removed bundled module")
	}

	view, err := h.Enable("telegram")
	if err != nil {
		t.Fatal(err)
	}
	if view["enabled"] != true || view["bundled"] != true {
		t.Fatalf("enable view = %v", view)
	}
	if !isRunning(h, "telegram") {
		t.Fatal("reinstalled module not started")
	}
	if ok, _ := ps.HasTombstone("telegram"); ok {
		t.Fatal("tombstone kept after enable")
	}
}

func TestRemoveExternalModuleWritesNoTombstone(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if _, err := h.Install(writeInstallSource(t, "echo", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	if err := h.Remove("echo"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := ps.HasTombstone("echo"); ok {
		t.Fatal("removing an external module wrote a tombstone")
	}
}

func TestInstallRejectsExternalModuleWithAgentsRuntime(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	src := writeModuleSource(t, `{"name":"ext","version":"1.0.0","protocol_version":2,"exec":"run.sh","permissions":["agents.runtime"]}`)
	_, err := h.Install(src)
	wantUserError(t, err, "permission_denied", http.StatusForbidden)
	if _, ok, _ := ps.Get("ext"); ok {
		t.Fatal("rejected module was recorded")
	}
	if _, statErr := os.Stat(h.dir("ext")); !os.IsNotExist(statErr) {
		t.Fatalf("rejected module left files: %v", statErr)
	}
}

func TestInstallRejectsNamesOfBundledModules(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	executable, manifest := bundledTelegram(t, "1.0.0")
	h.RegisterBundled(executable, manifest)
	_, err := h.Install(writeInstallSource(t, "telegram", "9.0.0"))
	wantUserError(t, err, "name_reserved", http.StatusConflict)

	if err := ps.Upsert(Record{Name: "core", Version: "1.0.0", ProtocolVersion: 1, Exec: "run.sh", Bundled: true}); err != nil {
		t.Fatal(err)
	}
	_, err = h.Install(writeInstallSource(t, "core", "2.0.0"))
	wantUserError(t, err, "name_reserved", http.StatusConflict)

	if err := ps.AddTombstone("gone"); err != nil {
		t.Fatal(err)
	}
	_, err = h.Install(writeInstallSource(t, "gone", "1.0.0"))
	wantUserError(t, err, "name_reserved", http.StatusConflict)
	if ok, _ := ps.HasTombstone("gone"); !ok {
		t.Fatal("a rejected install cleared the tombstone")
	}
}

func TestInstallRejectsCapabilityConflicts(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	_, err := h.Install(writeModuleSource(t, `{"name":"looper","version":"1.0.0","protocol_version":2,"exec":"run.sh","capabilities":["loop"]}`))
	ue := wantUserError(t, err, "capability_conflict", http.StatusConflict)
	if !strings.Contains(ue.Msg, "loop") {
		t.Fatalf("message %q does not name the capability", ue.Msg)
	}
	if _, err := h.Install(writeModuleSource(t, `{"name":"first","version":"1.0.0","protocol_version":2,"exec":"run.sh","capabilities":["scripts"]}`)); err != nil {
		t.Fatalf("module capability rejected: %v", err)
	}
	_, err = h.Install(writeModuleSource(t, `{"name":"second","version":"1.0.0","protocol_version":2,"exec":"run.sh","capabilities":["scripts"]}`))
	ue = wantUserError(t, err, "capability_conflict", http.StatusConflict)
	if !strings.Contains(ue.Msg, "first") {
		t.Fatalf("message %q does not name the owner", ue.Msg)
	}
	if _, err := h.Install(writeModuleSource(t, `{"name":"first","version":"1.1.0","protocol_version":2,"exec":"run.sh","capabilities":["scripts"]}`)); err != nil {
		t.Fatalf("upgrade of the owner rejected: %v", err)
	}
}

func TestInstallChecksRequires(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	h.cfg.CoreVersion = "v0.116.0-rc.1+abc"
	_, err := h.Install(writeModuleSource(t, `{"name":"future","version":"1.0.0","protocol_version":2,"exec":"run.sh","requires":{"core":">=0.117.0"}}`))
	ue := wantUserError(t, err, "requires_unmet", http.StatusConflict)
	if !strings.Contains(ue.Msg, "0.117.0") {
		t.Fatalf("message %q does not name the floor", ue.Msg)
	}
	if _, err := h.Install(writeModuleSource(t, `{"name":"now","version":"1.0.0","protocol_version":2,"exec":"run.sh","requires":{"core":">=0.116.0"}}`)); err != nil {
		t.Fatalf("satisfied core floor rejected: %v", err)
	}
	_, err = h.Install(writeModuleSource(t, `{"name":"needy","version":"1.0.0","protocol_version":2,"exec":"run.sh","requires":{"modules":{"ghost":"","now":""}}}`))
	ue = wantUserError(t, err, "requires_unmet", http.StatusConflict)
	if !strings.Contains(ue.Msg, "ghost") || strings.Contains(ue.Msg, "now") {
		t.Fatalf("message %q does not name only the missing module", ue.Msg)
	}
	if _, err := h.Disable("now"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(writeModuleSource(t, `{"name":"needs-now","version":"1.0.0","protocol_version":2,"exec":"run.sh","requires":{"modules":{"now":""}}}`)); err != nil {
		t.Fatalf("installed (disabled) required module rejected: %v", err)
	}
	h.cfg.CoreVersion = "dev"
	if _, err := h.Install(writeModuleSource(t, `{"name":"devbuild","version":"1.0.0","protocol_version":2,"exec":"run.sh","requires":{"core":">=99.0.0"}}`)); err != nil {
		t.Fatalf("unparsable running version must pass: %v", err)
	}
}

func TestCoreSatisfies(t *testing.T) {
	t.Parallel()
	tests := []struct {
		floor, running string
		want           bool
	}{
		{">=0.117.0", "0.117.0", true},
		{">=0.117.0", "0.117.1", true},
		{">=0.117.0", "0.116.9", false},
		{">=0.117.0", "1.0.0", true},
		{">=0.10.0", "0.9.0", false},
		{">=0.117.0", "v0.118.0-beta+x", true},
		{">=0.117.0", "devel", true},
	}
	for _, tc := range tests {
		if got := coreSatisfies(tc.floor, tc.running); got != tc.want {
			t.Errorf("coreSatisfies(%q, %q) = %v, want %v", tc.floor, tc.running, got, tc.want)
		}
	}
}

func TestEnsureBundledCopiesAgentBins(t *testing.T) {
	t.Parallel()
	h, _, _ := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	dir := t.TempDir()
	manifest := Manifest{Name: "scripts", Version: "1.0.0", ProtocolVersion: 2, Exec: "tariboy-module-scripts",
		Permissions: []string{"agents.runtime"}}
	manifest.AgentBins = []modproto.AgentBin{{Name: "tscripts", Exec: "tariboy-scripts"}}
	executable := filepath.Join(dir, manifest.Exec)
	if err := os.WriteFile(executable, []byte("module"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.EnsureBundled(executable, manifest); err == nil {
		t.Fatal("EnsureBundled succeeded without the agent bin sibling")
	}
	if err := os.WriteFile(filepath.Join(dir, "tariboy-scripts"), []byte("client"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.EnsureBundled(executable, manifest); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(h.versionDir("scripts", "1.0.0"), "tariboy-scripts"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("agent bin mode = %v, want executable", info.Mode())
	}
}

func TestModulesOffHostStartsNothing(t *testing.T) {
	t.Parallel()
	h, _, ps := newHost(t, &nameRunner{})
	t.Cleanup(h.StopAll)
	if err := ps.Upsert(Record{Name: "echo", Version: "1.0.0", ProtocolVersion: 1, Types: []string{"tool"}, Exec: "run.sh"}); err != nil {
		t.Fatal(err)
	}
	if err := ps.SetEnabled("echo", false); err != nil {
		t.Fatal(err)
	}
	cfg := h.cfg
	cfg.ModulesOff = true
	off := NewHost(cfg)
	t.Cleanup(off.StopAll)
	if !off.ModulesOff() {
		t.Fatal("ModulesOff() = false")
	}
	if err := off.Start(Record{Name: "echo", Version: "1.0.0", ProtocolVersion: 1, Exec: "run.sh"}); !errors.Is(err, ErrModulesOff) {
		t.Fatalf("Start with modules off = %v, want ErrModulesOff", err)
	}
	view, err := off.Enable("echo")
	if err != nil {
		t.Fatal(err)
	}
	if view["enabled"] != true || isRunning(off, "echo") {
		t.Fatalf("enable with modules off view=%v running=%v", view, isRunning(off, "echo"))
	}
}
