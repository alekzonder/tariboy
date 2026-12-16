package plugins

import (
	"context"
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

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ErrModulesOff is returned by Start while the daemon runs with modules off
// (--modules=off or TARIBOY_MODULES=off): no managed process starts.
var ErrModulesOff = errors.New("modules are off")

// ModulesOff reports whether the host was built with modules off.
func (h *Host) ModulesOff() bool { return h.cfg.ModulesOff }

func (h *Host) reserveLifecycle(name string) (func(), error) {
	if h.supervised[name] != nil {
		return h.reserveSupervised(name)
	}
	return h.reserveChange(Manifest{Name: name})
}

// Disable turns the plugin off: the record is disabled, the disabled marker is
// written and the process is stopped. The state survives a daemon restart. It
// returns the plugin's Inspect view.
func (h *Host) Disable(name string) (map[string]any, error) {
	release, err := h.reserveLifecycle(name)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := h.checkRemovalPending(name); err != nil {
		return nil, err
	}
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
	h.rebuildMailKinds()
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
	release, err := h.reserveLifecycle(name)
	if err != nil {
		return nil, err
	}
	result, err := h.enable(name)
	if h.supervised[name] != nil {
		defer release()
	} else {
		// Reinstall takes its own reservation with the source dependencies.
		release()
	}
	if err == ErrNotFound {
		return h.enableFromBundled(name)
	}
	return result, err
}

func (h *Host) enable(name string) (map[string]any, error) {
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
		return nil, ErrNotFound
	}
	if err := h.checkRemovalPending(name); err != nil {
		return nil, err
	}
	if err := h.checkInstalledRequirements(rec); err != nil {
		return nil, err
	}
	if err := h.removeDisabledMarker(name); err != nil {
		return nil, err
	}
	if err := h.cfg.Store.SetEnabled(name, true); err != nil {
		return nil, err
	}
	h.rebuildMailKinds()
	rec.Enabled = true
	if err := h.start(rec); err != nil && !errors.Is(err, ErrModulesOff) {
		return nil, err
	}
	return h.Inspect(name)
}

func (h *Host) enableFromBundled(name string) (map[string]any, error) {
	src, ok := h.bundledSource(name)
	if !ok {
		return nil, ErrNotFound
	}
	installed, err := h.ensureBundled(context.Background(), src.Executable, src.Manifest, true)
	if err != nil {
		return nil, err
	}
	if !installed {
		return nil, ErrNotFound
	}
	if h.supervised[name] != nil {
		return h.enable(name)
	}
	return h.Inspect(name)
}

// stopWait stops the plugin's life with the module.stop reason and waits
// until it has drained, at most drainGrace.
func (h *Host) stopWait(name, reason string) {
	rp := h.stop(name, reason)
	if rp == nil {
		return
	}
	select {
	case <-rp.done:
	case <-h.cfg.DrainAfter(h.drainGraceFor(name)):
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
	m, _ := h.moduleManifest(rec)
	return m.Permissions, m.Capabilities
}

// moduleManifest returns the plugin.json of a protocol 2 record; ok is false
// for a protocol 1 record or an unreadable manifest.
func (h *Host) moduleManifest(rec Record) (Manifest, bool) {
	if rec.ProtocolVersion != modproto.ProtocolV2 {
		return Manifest{}, false
	}
	m, err := h.declaredManifest(rec)
	if err != nil {
		return Manifest{}, false
	}
	return m, true
}

// checkInstall runs the install-time checks of a manifest: permissions, the
// reserved names of bundled modules (operator installs only), capability
// conflicts. reserveChange checks the dependency graph.
func (h *Host) checkInstall(m Manifest, opts installOptions) error {
	if err := checkGrants(m, opts.grants); err != nil {
		return err
	}
	if err := checkPermissions(m, opts.bundled, opts.supervised != nil); err != nil {
		return err
	}
	if !opts.bundled {
		if err := h.checkNameFree(m.Name); err != nil {
			return err
		}
	}
	return h.checkCapabilities(m)
}

// checkNameFree rejects an operator install that would take the name of a
// module shipped with tariboy: an embedded module, a registered bundled
// source, a bundled record or a tombstone of a removed bundled module.
func (h *Host) checkNameFree(name string) error {
	reserved := func() error {
		return api.UserError{Code: "name_reserved", Status: http.StatusConflict,
			Msg: fmt.Sprintf("plugin name %s is reserved for a module shipped with tariboy", name)}
	}
	if h.isEmbedded(name) || h.supervised[name] != nil {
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
// capability that is not a module capability), and a capability, a mail kind,
// an address scheme or a one-provider hook (iteration.prepare, mail.tidy) that
// another installed plugin or an embedded module already declares: each has
// one owner.
func (h *Host) checkCapabilities(m Manifest) error {
	if len(m.Capabilities) == 0 && len(m.Mail.Kinds) == 0 && len(m.Mail.AddressSchemes) == 0 && len(oneProviderHooks(m)) == 0 {
		return nil
	}
	for _, c := range m.Capabilities {
		if _, builtin := imagecontract.Builtin(c); builtin {
			if _, module := imagecontract.ModuleCapabilityRoutes[c]; !module {
				return capabilityConflict("module %s declares capability %q, which the core provides", m.Name, c)
			}
		}
	}
	owners, err := h.declaringModules()
	if err != nil {
		return err
	}
	for _, owner := range slices.Sorted(maps.Keys(owners)) {
		if owner == m.Name {
			continue
		}
		if err := ownershipConflict(m, owner, owners[owner]); err != nil {
			return err
		}
	}
	return nil
}

func capabilityConflict(format string, args ...any) error {
	return api.UserError{Code: "capability_conflict", Status: http.StatusConflict, Msg: fmt.Sprintf(format, args...)}
}

// ownershipConflict is the capability_conflict error of the first capability,
// mail kind, address scheme or one-provider hook of m that other, the manifest
// of plugin owner, declares too; nil when they share none.
func ownershipConflict(m Manifest, owner string, other Manifest) error {
	for _, set := range []struct {
		what, verb   string
		mine, theirs []string
	}{
		{"capability", "provides", m.Capabilities, other.Capabilities},
		{"mail kind", "declares", m.Mail.kindNames(), other.Mail.kindNames()},
		{"address scheme", "declares", m.Mail.AddressSchemes, other.Mail.AddressSchemes},
		{"hook", "provides", oneProviderHooks(m), other.Hooks},
	} {
		for _, item := range set.mine {
			if slices.Contains(set.theirs, item) {
				return capabilityConflict("module %s declares %s %q, which plugin %s already %s", m.Name, set.what, item, owner, set.verb)
			}
		}
	}
	return nil
}

// declaringModules returns the manifest of each installed protocol 2 plugin
// (enabled or not) and each embedded module, by name. An embedded module
// replaces a record of its name; a protocol 1 record supplies only
// its recorded identity. An unreadable manifest declares nothing.
func (h *Host) declaringModules() (map[string]Manifest, error) {
	recs, err := h.cfg.Store.List()
	if err != nil {
		return nil, err
	}
	out := map[string]Manifest{}
	for _, rec := range recs {
		if rec.ProtocolVersion == ProtocolVersion {
			out[rec.Name] = Manifest{Name: rec.Name, Version: rec.Version}
		} else {
			out[rec.Name], _ = h.moduleManifest(rec)
		}
	}
	for _, e := range h.embeddedModules() {
		out[e.manifest.Name] = e.manifest
	}
	return out, nil
}

type moduleChange struct {
	dependencies []string
	done         chan struct{}
}

// A change reserves the module and pins its transitive providers until
// activation or rollback. Independent changes can proceed during a drain.
func (h *Host) reserveChange(m Manifest) (func(), error) {
	release, _, err := h.tryReserveChange(m)
	return release, err
}

// Capture the conflicting reservation under graphMu so a waiter cannot miss its release.
func (h *Host) tryReserveChange(m Manifest) (func(), <-chan struct{}, error) {
	h.graphMu.Lock()
	defer h.graphMu.Unlock()
	order, err := h.changeOrder(m)
	if err != nil {
		return nil, nil, err
	}
	for name, change := range h.changes {
		if slices.Contains(order, name) || slices.Contains(change.dependencies, m.Name) {
			return nil, change.done, fmt.Errorf("module %s lifecycle change in progress", name)
		}
	}
	done := make(chan struct{})
	h.changes[m.Name] = moduleChange{dependencies: order, done: done}
	return func() {
		h.graphMu.Lock()
		delete(h.changes, m.Name)
		close(done)
		h.graphMu.Unlock()
	}, nil, nil
}

func (h *Host) changeOrder(m Manifest) ([]string, error) {
	if m.Version == "" { // Removal must work even with an unreadable declaration.
		return []string{m.Name}, nil
	}
	graph, err := h.declaringModules()
	if err != nil {
		return nil, err
	}
	// After upsert, other installs see only the candidate. Keep rollback
	// providers pinned too, without requiring a valid old graph for repair.
	previous, err := h.dependencyOrder(graph, m.Name)
	if err != nil {
		previous = slices.Collect(maps.Keys(graph[m.Name].Requires.Modules))
	}
	graph[m.Name] = m
	order, err := h.dependencyOrder(graph, m.Name)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(graph)) {
		if required, ok := graph[name].Requires.Modules[m.Name]; ok {
			if err := checkProvider(name, m.Name, required, m); err != nil {
				return nil, err
			}
		}
	}
	return append(order, previous...), nil
}

func (h *Host) checkInstalledRequirements(rec Record) error {
	if rec.ProtocolVersion != modproto.ProtocolV2 {
		return nil
	}
	m, err := h.declaredManifest(rec)
	if err != nil {
		return err
	}
	return h.checkRequirements(m)
}

func (h *Host) checkRequirements(m Manifest) error {
	if len(m.Requires.Modules) == 0 && m.Requires.Core == "" {
		return nil
	}
	graph, err := h.declaringModules()
	if err != nil {
		return err
	}
	graph[m.Name] = m
	_, err = h.dependencyOrder(graph, m.Name)
	return err
}

func unmet(format string, args ...any) error {
	return api.UserError{Code: "requires_unmet", Status: http.StatusConflict, Msg: fmt.Sprintf(format, args...)}
}

// dependencyOrder visits only the requested component. A broken declaration
// elsewhere must not prevent startup or repair.
func (h *Host) dependencyOrder(graph map[string]Manifest, root string) ([]string, error) {
	running := h.cfg.CoreVersion
	if running == "" {
		running = version.Version
	}
	var order []string
	visited := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		if done, seen := visited[name]; seen {
			if !done {
				return unmet("module dependency cycle at %s", name)
			}
			return nil
		}
		visited[name] = false
		req := graph[name].Requires
		if req.Core != "" && !coreSatisfies(req.Core, running) {
			return unmet("module %s requires core %s (running %s)", name, req.Core, running)
		}
		for _, provider := range slices.Sorted(maps.Keys(req.Modules)) {
			if err := checkProvider(name, provider, req.Modules[provider], graph[provider]); err != nil {
				return err
			}
			if err := visit(provider); err != nil {
				return err
			}
		}
		visited[name] = true
		order = append(order, name)
		return nil
	}
	err := visit(root)
	return order, err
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
