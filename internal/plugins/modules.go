package plugins

import (
	"context"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// ModuleInfo is one installed protocol 2 module: its active manifest, read
// from the plugin.json of its version directory, and its state.
type ModuleInfo struct {
	Name     string
	Manifest Manifest
	Enabled  bool
	Running  bool
	Bundled  bool
}

// Modules lists the installed protocol 2 modules by name. A module whose
// manifest cannot be read is logged and left out.
func (h *Host) Modules() []ModuleInfo {
	recs, err := h.cfg.Store.List()
	if err != nil {
		h.cfg.Log.Warn("list modules", "err", err)
		return nil
	}
	var out []ModuleInfo
	for _, rec := range recs {
		if rec.ProtocolVersion != modproto.ProtocolV2 {
			continue
		}
		m, err := LoadManifest(h.packageDir(rec))
		if err != nil {
			h.cfg.Log.Warn("module manifest unreadable", "plugin", rec.Name, "err", err)
			continue
		}
		_, running := h.RunningSocket(rec.Name)
		out = append(out, ModuleInfo{Name: rec.Name, Manifest: m, Enabled: rec.Enabled, Running: running, Bundled: rec.Bundled})
	}
	return out
}

// RunningSocket returns the socket of the named plugin while it is running.
func (h *Host) RunningSocket(name string) (string, bool) {
	sock, err := h.socketIfRunning(name)
	return sock, err == nil
}

// Hook calls the hook name of a running module (POST /hooks/<name>) with in
// as the JSON body and decodes the result into out (nil skips it). timeout
// bounds the call; zero means modproto.HookTimeout. A module that is not
// running gives ErrNotRunning.
func (h *Host) Hook(module, name string, in, out any, timeout time.Duration) error {
	sock, err := h.socketIfRunning(module) // ErrInvalidName or ErrNotRunning
	if err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = modproto.HookTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return NewClient(sock).Hook(ctx, name, in, out)
}
