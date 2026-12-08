package plugins

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/version"
)

// ErrModulesOff is returned by Start while the daemon runs with modules off
// (--modules=off or TARIBOY_MODULES=off): no managed process starts.
var ErrModulesOff = errors.New("modules are off")

// ModulesOff reports whether the host was built with modules off.
func (h *Host) ModulesOff() bool { return h.cfg.ModulesOff }

// Disable turns the plugin off: the record is disabled, the disabled marker is
// written and the process is stopped. The state survives a daemon restart. It
// returns the plugin's Inspect view.
func (h *Host) Disable(name string) (map[string]any, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := h.refuseEmbedded(name); err != nil {
		return nil, err
	}
	if _, ok, err := h.cfg.Store.Get(name); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrNotFound
	}
	if err := h.cfg.Store.SetEnabled(name, false); err != nil {
		return nil, err
	}
	if err := h.writeDisabledMarker(name); err != nil {
		return nil, err
	}
	h.stopWait(name, modproto.StopReasonDisable)
	return h.Inspect(name)
}

// Enable turns the plugin on: the marker is removed, the record enabled and
// the process started (unless modules are off). A name without a record whose
// bundled source is registered, such as a bundled module the operator removed,
// is installed again from that source and its tombstone cleared. It returns
// the plugin's Inspect view.
func (h *Host) Enable(name string) (map[string]any, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := h.refuseEmbedded(name); err != nil {
		return nil, err
	}
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return h.enableFromBundled(name)
	}
	if err := h.removeDisabledMarker(name); err != nil {
		return nil, err
	}
	if err := h.cfg.Store.SetEnabled(name, true); err != nil {
		return nil, err
	}
	rec.Enabled = true
	if err := h.Start(rec); err != nil && !errors.Is(err, ErrModulesOff) {
		return nil, err
	}
	return h.Inspect(name)
}

func (h *Host) enableFromBundled(name string) (map[string]any, error) {
	src, ok := h.bundledSource(name)
	if !ok {
		return nil, ErrNotFound
	}
	installed, err := h.ensureBundled(src.Executable, src.Manifest, true)
	if err != nil {
		return nil, err
	}
	if !installed {
		return nil, ErrNotFound
	}
	return h.Inspect(name)
}

// stopWait stops the plugin's life with the module.stop reason and waits
// until it has drained, at most drainGrace.
func (h *Host) stopWait(name, reason string) {
	h.mu.Lock()
	rp := h.running[name]
	h.mu.Unlock()
	if rp == nil {
		return
	}
	h.stop(name, reason)
	select {
	case <-rp.done:
	case <-h.cfg.DrainAfter(h.drainGrace()):
		h.cfg.Log.Warn("plugin stop: instance did not drain before deadline", "plugin", name)
	}
}

func (h *Host) disabledMarker(name string) string {
	return filepath.Join(h.dir(name), disabledMarkerFile)
}

func (h *Host) writeDisabledMarker(name string) error {
	if err := os.MkdirAll(h.dir(name), 0o700); err != nil {
		return err
	}
	return os.WriteFile(h.disabledMarker(name), nil, 0o600)
}

func (h *Host) removeDisabledMarker(name string) error {
	if err := os.Remove(h.disabledMarker(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// syncDisabledMarker makes the marker match the record: the database wins.
func (h *Host) syncDisabledMarker(rec Record) error {
	if rec.Enabled {
		return h.removeDisabledMarker(rec.Name)
	}
	return h.writeDisabledMarker(rec.Name)
}

// packageDir is the directory that holds rec's plugin.json and executable:
// its version directory, or the name directory of the legacy layout.
func (h *Host) packageDir(rec Record) string {
	dir := h.versionDir(rec.Name, rec.Version)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return h.dir(rec.Name)
	}
	return dir
}

// moduleDeclarations returns the permissions and capabilities of a protocol 2
// record from its plugin.json; a protocol 1 record or an unreadable manifest
// declares none.
func (h *Host) moduleDeclarations(rec Record) (permissions, capabilities []string) {
	if rec.ProtocolVersion != modproto.ProtocolV2 {
		return nil, nil
	}
	m, err := LoadManifest(h.packageDir(rec))
	if err != nil {
		return nil, nil
	}
	return m.Permissions, m.Capabilities
}

// checkInstall runs the install-time checks of a manifest: permissions, the
// reserved names of bundled modules (operator installs only), capability
// conflicts and requires.
func (h *Host) checkInstall(m Manifest, bundled bool) error {
	if err := CheckPermissions(m, bundled); err != nil {
		return err
	}
	if !bundled {
		if err := h.checkNameFree(m.Name); err != nil {
			return err
		}
	}
	if err := h.checkCapabilities(m); err != nil {
		return err
	}
	return h.checkRequires(m)
}

// checkNameFree rejects an operator install that would take the name of a
// module shipped with tariboy: an embedded module, a registered bundled
// source, a bundled record or a tombstone of a removed bundled module.
func (h *Host) checkNameFree(name string) error {
	reserved := func() error {
		return api.UserError{Code: "name_reserved", Status: http.StatusConflict,
			Msg: fmt.Sprintf("plugin name %s is reserved for a module shipped with tariboy", name)}
	}
	if h.isEmbedded(name) {
		return reserved()
	}
	if _, ok := h.bundledSource(name); ok {
		return reserved()
	}
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if ok && rec.Bundled {
		return reserved()
	}
	tombstoned, err := h.cfg.Store.HasTombstone(name)
	if err != nil {
		return err
	}
	if tombstoned {
		return reserved()
	}
	return nil
}

// checkCapabilities rejects a capability the core provides itself (a built-in
// capability that is not a module capability) or one another installed plugin
// already declares.
func (h *Host) checkCapabilities(m Manifest) error {
	if len(m.Capabilities) == 0 {
		return nil
	}
	conflict := func(format string, args ...any) error {
		return api.UserError{Code: "capability_conflict", Status: http.StatusConflict, Msg: fmt.Sprintf(format, args...)}
	}
	for _, c := range m.Capabilities {
		if _, builtin := imagecontract.Builtin(c); builtin {
			if _, module := imagecontract.ModuleCapabilityRoutes[c]; !module {
				return conflict("module %s declares capability %q, which the core provides", m.Name, c)
			}
		}
	}
	providers, err := h.capabilityProviders()
	if err != nil {
		return err
	}
	for _, owner := range slices.Sorted(maps.Keys(providers)) {
		if owner == m.Name {
			continue
		}
		for _, c := range m.Capabilities {
			if slices.Contains(providers[owner], c) {
				return conflict("module %s declares capability %q, which plugin %s already provides", m.Name, c, owner)
			}
		}
	}
	return nil
}

// capabilityProviders returns the capabilities each installed plugin and
// each embedded module declares, by name.
func (h *Host) capabilityProviders() (map[string][]string, error) {
	recs, err := h.cfg.Store.List()
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, rec := range recs {
		_, out[rec.Name] = h.moduleDeclarations(rec)
	}
	for _, e := range h.embeddedModules() {
		out[e.manifest.Name] = e.manifest.Capabilities
	}
	return out, nil
}

// checkRequires rejects a manifest whose requires.core floor is above the
// running version or whose requires.modules names a plugin that is not
// installed (enabled or not).
func (h *Host) checkRequires(m Manifest) error {
	var missing []string
	running := h.cfg.CoreVersion
	if running == "" {
		running = version.Version
	}
	if m.Requires.Core != "" && !coreSatisfies(m.Requires.Core, running) {
		missing = append(missing, fmt.Sprintf("core %s (running %s)", m.Requires.Core, running))
	}
	for _, name := range slices.Sorted(maps.Keys(m.Requires.Modules)) {
		_, ok, err := h.cfg.Store.Get(name)
		if err != nil {
			return err
		}
		if !ok && !h.isEmbedded(name) {
			missing = append(missing, "module "+name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return api.UserError{Code: "requires_unmet", Status: http.StatusConflict,
		Msg: fmt.Sprintf("module %s requires %s", m.Name, strings.Join(missing, ", "))}
}

// coreSatisfies reports whether the running version meets floor (">=X.Y.Z").
// A leading v and a pre-release or build suffix of the running version are
// ignored; a running version that does not parse, such as a dev build string,
// passes.
func coreSatisfies(floor, running string) bool {
	want, ok := parseCoreFloor(floor)
	if !ok {
		return false
	}
	running = strings.TrimPrefix(running, "v")
	if i := strings.IndexAny(running, "-+"); i >= 0 {
		running = running[:i]
	}
	have, ok := parseVersionTriple(running)
	if !ok {
		return true
	}
	for i := range have {
		if have[i] != want[i] {
			return have[i] > want[i]
		}
	}
	return true
}

// parseCoreFloor parses a requires.core value, which is exactly ">=X.Y.Z".
func parseCoreFloor(s string) ([3]int, bool) {
	rest, ok := strings.CutPrefix(s, ">=")
	if !ok {
		return [3]int{}, false
	}
	return parseVersionTriple(rest)
}

// parseVersionTriple parses "X.Y.Z" of decimal digits.
func parseVersionTriple(s string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return out, false
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
