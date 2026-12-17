package modulehost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ModuleInfo is one installed protocol 2 module: its active manifest, read
// from the module.json of its version directory, and its state.
type ModuleInfo struct {
	Name     string
	Manifest Manifest
	Enabled  bool
	Running  bool
	Bundled  bool
}

var errListModules = errors.New("cannot list installed modules")

// Modules lists the installed protocol 2 modules by name, the embedded
// modules included (enabled and bundled; a record of the same name is left
// out). A module whose manifest cannot be read is logged and left out.
func (h *Host) Modules() []ModuleInfo {
	out, err := h.ModulesWithError()
	if errors.Is(err, errListModules) {
		return nil
	}
	return out
}

// ModulesWithError keeps known modules on a store failure and reports
// unreadable manifests of enabled modules without exposing their contents.
func (h *Host) ModulesWithError() ([]ModuleInfo, error) {
	var out []ModuleInfo
	for _, e := range h.embeddedModules() {
		out = append(out, ModuleInfo{Name: e.manifest.Name, Manifest: e.manifest, Enabled: true, Running: e.running, Bundled: true})
	}
	var errs []error
	recs, err := h.cfg.Store.List()
	if err != nil {
		h.cfg.Log.Warn("list modules", "err", err)
		// An unrelated corrupt row must not prevent maintenance of the
		// supervised providers. Confirm each record independently.
		recs = nil
		for name := range h.supervised {
			if rec, ok, err := h.cfg.Store.Get(name); err == nil && ok {
				recs = append(recs, rec)
			}
		}
		errs = append(errs, errListModules)
	}
	for _, rec := range recs {
		if !h.hasModuleDeclaration(rec) {
			continue
		}
		m, err := h.declaredManifest(rec)
		if err != nil {
			h.cfg.Log.Warn("module manifest unreadable", "module", rec.Name, "err", err)
			if rec.Enabled && !h.cfg.ModulesOff {
				errs = append(errs, fmt.Errorf("module %s: manifest unreadable", rec.Name))
			}
			continue
		}
		_, running := h.RunningSocket(rec.Name)
		out = append(out, ModuleInfo{Name: rec.Name, Manifest: m, Enabled: rec.Enabled && !h.supervisedUnavailable(rec.Name), Running: running, Bundled: rec.Bundled})
	}
	slices.SortStableFunc(out, func(a, b ModuleInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, errors.Join(errs...)
}

func (h *Host) hasModuleDeclaration(rec Record) bool {
	return !h.isEmbedded(rec.Name) && (rec.ProtocolVersion == modproto.ProtocolV2 || h.supervised[rec.Name] != nil)
}

// Keep the verified declaration while the process or its installed files
// are unavailable. Changed module.json bytes cannot supply hooks or bins.
func (h *Host) declaredManifest(rec Record) (Manifest, error) {
	if p := h.supervised[rec.Name]; p != nil {
		return p.source.Manifest, nil
	}
	return LoadManifest(h.packageDir(rec))
}

// AgentPrograms returns the agent programs of the installed and enabled
// protocol 2 modules: program name to the file in the module's active version
// directory, the target its link has while the module serves. With modules
// off it returns none, since no module starts. A module whose manifest cannot
// be read has none, and so has an embedded module and a record of its name.
func (h *Host) AgentPrograms() map[string]string {
	out := map[string]string{}
	if h.cfg.ModulesOff {
		return out
	}
	recs, err := h.cfg.Store.List()
	if err != nil {
		h.cfg.Log.Warn("list modules", "err", err)
		return out
	}
	for _, rec := range recs {
		if !rec.Enabled || rec.ProtocolVersion != modproto.ProtocolV2 || h.isEmbedded(rec.Name) {
			continue
		}
		dir := h.packageDir(rec)
		m, err := h.declaredManifest(rec)
		if err != nil || len(m.AgentBins) == 0 {
			continue
		}
		// A retained link is executable before the supervisor starts.
		// Apply the same verification as a new launch.
		if h.supervised[rec.Name] != nil && h.verifySupervisedLaunch(context.Background(), rec) != nil {
			continue
		}
		for _, bin := range m.AgentBins {
			out[bin.Name] = filepath.Join(dir, bin.Exec)
		}
	}
	return out
}

// RunningSocket returns the socket of the named module while it is running.
func (h *Host) RunningSocket(name string) (string, bool) {
	sock, err := h.socketIfRunning(name)
	return sock, err == nil
}

// servingLifetime requires both a running provider and a live token. Stop
// can withdraw the provider before revoking its token. No host or process
// lock is held when consulting the token registry or calling a hook.
func (h *Host) servingLifetime(name string) <-chan struct{} {
	return h.servingIdentity(name).Lifetime()
}

func (h *Host) servingIdentity(name string) Identity {
	var token string
	h.embeddedMu.Lock()
	e := h.embedded[name]
	if e != nil && e.running {
		token = e.token
	}
	h.embeddedMu.Unlock()
	if e == nil {
		h.mu.Lock()
		if rp := h.running[name]; rp != nil {
			rp.mu.Lock()
			if rp.state == "running" {
				token = rp.token
			}
			rp.mu.Unlock()
		}
		h.mu.Unlock()
	}
	if token == "" {
		return Identity{}
	}
	id, ok := h.cfg.Tokens.Resolve(token)
	if !ok || id.Name != name || id.Protocol != modproto.ProtocolV2 {
		return Identity{}
	}
	return id
}

// Hook calls the hook name of a running module (POST /hooks/<name>) with in
// as the JSON body and decodes the result into out (nil skips it). timeout
// bounds the call; zero means modproto.HookTimeout. A module that is not
// running gives ErrNotRunning.
func (h *Host) Hook(module, name string, in, out any, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = modproto.HookTimeout
	}
	return h.hookContext(context.Background(), module, name, in, out, timeout)
}

// hookContext is Hook bounded by both ctx and timeout.
func (h *Host) hookContext(ctx context.Context, module, name string, in, out any, timeout time.Duration) error {
	sock, err := h.socketIfRunning(module) // ErrInvalidName or ErrNotRunning
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return NewClient(sock).Hook(ctx, name, in, out)
}
