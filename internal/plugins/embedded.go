package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/paths"
)

// EmbeddedEnv is what the daemon serves an embedded module with.
type EmbeddedEnv struct{ Name, Socket, Workdir, DaemonSocket, Token string }

// embeddedModule is one module the daemon serves in its own process: a
// protocol 2 manifest with a real socket and a real module token, but no
// executable, no store record and no package on disk. The fields are under
// Host.embeddedMu.
type embeddedModule struct {
	manifest Manifest
	token    string
	running  bool
	// active is set once OnModuleState(m, true) succeeded: the manifest is
	// active in the gateway until StopEmbedded withdraws it.
	active bool
	// down is set by MarkEmbeddedDown: the server ended on its own, the
	// token is revoked and the module cannot serve again, but its manifest
	// stays active.
	down bool
	// stopped is set by StopEmbedded: the token is revoked and the module
	// cannot serve again until AddEmbedded registers it anew.
	stopped bool
	// stopDelivery ends the address delivery ServeEmbedded started; nil
	// before. MarkEmbeddedDown and StopEmbedded call it.
	stopDelivery func()
}

// ErrEmbedded answers a lifecycle command on an embedded module.
func ErrEmbedded(name string) error {
	return api.UserError{Code: "module_embedded", Status: http.StatusConflict,
		Msg: fmt.Sprintf("module %s is part of the daemon in this version", name)}
}

// AddEmbedded registers a module the daemon serves in its own process. It
// validates m as a core module's manifest, makes the socket directory
// (HostConfig.EmbeddedSocketDir) exist with mode 0700, creates the working
// directory <plugins>/<name>/embedded with mode 0700, and mints the module
// token. A file at <dir>/<name>.sock is left alone: modkit.Serve removes a
// stale one after it took the module lock, so a daemon that starts while
// another still drains never unlinks the other's live socket. The module is not running yet. A socket path over the OS limit is
// refused with the error of paths.BindableSocketPath.
//
// The record and the files of an operator plugin of the same name are left
// alone: AddEmbedded only creates embedded/ inside <plugins>/<name>/, and the
// record is neither listed nor started while the name is embedded. The daemon
// calls AddEmbedded before StartAll, so such a plugin never starts; if a life
// of it does run (AddEmbedded called late), it is stopped first, which
// records its state as a stop does. A leftover process that provably belongs
// to that plugin is stopped as well.
func (h *Host) AddEmbedded(m Manifest) (EmbeddedEnv, error) {
	if err := checkEmbeddedManifest(m); err != nil {
		return EmbeddedEnv{}, err
	}
	if m.Name == "tasks" {
		m.OperatorDeadlines = TasksOperatorDeadlines()
	}
	e, err := h.reserveEmbedded(m)
	if err != nil {
		return EmbeddedEnv{}, err
	}
	// The entry is in the table, or dropped again on failure: the kind
	// rules follow either way.
	defer h.rebuildMailKinds()
	env, err := h.prepareEmbedded(e)
	if err != nil {
		h.dropEmbedded(e)
		return EmbeddedEnv{}, err
	}
	return env, nil
}

// TasksOperatorDeadlines returns fresh host rules for embedded Tasks
// and the verified test sibling. Manifests cannot declare these rules.
func TasksOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"POST /api/workflow-images/validate":           modproto.DeadlineCaller,
		"POST /api/workflow-images/build":              modproto.DeadlineWait,
		"GET /api/workflow-images":                     modproto.DeadlineCaller,
		"GET /api/workflow-images/{name}/{tag}":        modproto.DeadlineCaller,
		"DELETE /api/workflow-images/{name}/{tag}":     modproto.DeadlineCaller,
		"GET /api/workflow-images/{name}/{tag}/export": modproto.DeadlineCaller,
		"POST /api/workflow-image-imports":             modproto.DeadlineCaller,
	}
}

// reserveEmbedded enters m in the embedded table. A host that StopAll has
// begun to stop takes no new module. Stopping is checked again after the
// entry is in: when a StopAll began meanwhile, reserveEmbedded drops the
// entry itself and returns ErrHostStopping.
func (h *Host) reserveEmbedded(m Manifest) (*embeddedModule, error) {
	if h.isStopping() {
		return nil, ErrHostStopping
	}
	e := &embeddedModule{manifest: m}
	h.embeddedMu.Lock()
	if prev := h.embedded[m.Name]; prev != nil && !prev.stopped {
		h.embeddedMu.Unlock()
		return nil, fmt.Errorf("embedded module %s is already registered", m.Name)
	}
	h.embedded[m.Name] = e
	h.embeddedMu.Unlock()
	if h.isStopping() {
		h.dropEmbedded(e)
		return nil, ErrHostStopping
	}
	return e, nil
}

// dropEmbedded takes e out of the embedded table if it is still there.
func (h *Host) dropEmbedded(e *embeddedModule) {
	h.embeddedMu.Lock()
	if h.embedded[e.manifest.Name] == e {
		delete(h.embedded, e.manifest.Name)
	}
	h.embeddedMu.Unlock()
}

// checkEmbeddedManifest validates m as the manifest of a core module that has
// no executable.
func checkEmbeddedManifest(m Manifest) error {
	if err := m.validate(false); err != nil {
		return err
	}
	if !m.IsModule() {
		return fmt.Errorf("embedded module %s declares protocol_version %d, want %d", m.Name, m.ProtocolVersion, modproto.ProtocolV2)
	}
	return checkPermissions(m, true, true)
}

// prepareEmbedded makes the directories and the socket path of e ready and
// mints its token. It returns ErrHostStopping, and revokes the new token,
// when a concurrent StopEmbedded stopped the entry meanwhile.
func (h *Host) prepareEmbedded(e *embeddedModule) (EmbeddedEnv, error) {
	name := e.manifest.Name
	sock, err := h.embeddedSocket(name)
	if err != nil {
		return EmbeddedEnv{}, err
	}
	h.stopWait(name, modproto.StopReasonStop)
	h.evictLeftover(name, h.SocketPath(name))
	if err := privateDir(h.cfg.EmbeddedSocketDir); err != nil {
		return EmbeddedEnv{}, err
	}
	// A socket file at sock is left alone: it may be the live socket of a
	// daemon that still drains. modkit.Serve removes a stale one once it
	// holds the module lock.
	workdir := h.embeddedWorkdir(name)
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		return EmbeddedEnv{}, err
	}
	if err := os.Chmod(workdir, 0o700); err != nil {
		return EmbeddedEnv{}, err
	}
	tok, err := h.cfg.Tokens.mint(moduleIdentity(e.manifest, true), true)
	if err != nil {
		return EmbeddedEnv{}, err
	}
	h.embeddedMu.Lock()
	stopped := e.stopped // StopEmbedded ran meanwhile
	if !stopped {
		e.token = tok
	}
	h.embeddedMu.Unlock()
	if stopped {
		h.cfg.Tokens.Revoke(tok)
		return EmbeddedEnv{}, ErrHostStopping
	}
	return EmbeddedEnv{Name: name, Socket: sock, Workdir: workdir, DaemonSocket: h.cfg.DaemonSocket, Token: tok}, nil
}

// embeddedSocket is the socket path of the embedded module name:
// <EmbeddedSocketDir>/<name>.sock. It is an error when the host has no
// socket directory or the path is over the OS limit.
func (h *Host) embeddedSocket(name string) (string, error) {
	if h.cfg.EmbeddedSocketDir == "" {
		return "", fmt.Errorf("embedded module %s: the plugin host has no embedded socket directory", name)
	}
	sock := h.embeddedSocketPath(name)
	if err := paths.BindableSocketPath(sock); err != nil {
		return "", fmt.Errorf("embedded module %s: %w", name, err)
	}
	return sock, nil
}

// embeddedSocketPath is <EmbeddedSocketDir>/<name>.sock.
func (h *Host) embeddedSocketPath(name string) string {
	return filepath.Join(h.cfg.EmbeddedSocketDir, name+".sock")
}

// privateDir makes dir, a directory of the daemon's own, exist with mode
// 0700: modkit.Serve refuses a socket directory with group or other bits.
// An existing one with such bits is tightened.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return nil
	}
	return os.Chmod(dir, 0o700)
}

// embeddedWorkdir is the working directory of the embedded module name. It is
// not the workdir of a plugin, so the data of an operator plugin of the same
// name stays its own.
func (h *Host) embeddedWorkdir(name string) string {
	return filepath.Join(h.dir(name), embeddedDirName)
}

// ServeEmbedded marks the module running and activates it
// (OnModuleState(m, true)), then starts the delivery of the letters to its
// mail addresses. An activation error is returned and the module stays not
// running.
func (h *Host) ServeEmbedded(name string) error {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	h.embeddedMu.Lock()
	e := h.embedded[name]
	switch {
	case e == nil:
		h.embeddedMu.Unlock()
		return fmt.Errorf("%w: embedded module %q", ErrNotFound, name)
	case e.stopped:
		h.embeddedMu.Unlock()
		return fmt.Errorf("embedded module %s is stopped", name)
	case e.down:
		h.embeddedMu.Unlock()
		return fmt.Errorf("embedded module %s is down", name)
	case e.running:
		h.embeddedMu.Unlock()
		return nil
	}
	// Running before the activation, so the activated routes find the socket.
	e.running = true
	m := e.manifest
	h.embeddedMu.Unlock()
	if h.cfg.OnModuleState != nil {
		if err := h.cfg.OnModuleState(m, true); err != nil {
			h.embeddedMu.Lock()
			e.running = false
			h.embeddedMu.Unlock()
			return err
		}
	}
	stop := h.startAddressDelivery(context.Background(), m)
	h.embeddedMu.Lock()
	e.active = true
	e.stopDelivery = stop
	h.embeddedMu.Unlock()
	return nil
}

// MarkEmbeddedDown records that the server of the embedded module name ended
// on its own: the module is no longer running and its token is revoked, but
// its manifest stays active, so the gateway answers its routes 503
// module_unavailable, as for any installed module that does not answer, and
// the listing shows it stopped. It cannot serve again; StopEmbedded still
// withdraws it. An unknown, down or stopped name is a no-op.
func (h *Host) MarkEmbeddedDown(name string) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	h.embeddedMu.Lock()
	e := h.embedded[name]
	if e == nil || e.stopped || e.down {
		h.embeddedMu.Unlock()
		return
	}
	tok, stop := e.token, e.stopDelivery
	e.token, e.running, e.down, e.stopDelivery = "", false, true, nil
	h.embeddedMu.Unlock()
	if stop != nil {
		stop()
	}
	if tok != "" {
		h.cfg.Tokens.Revoke(tok)
	}
}

// StopEmbedded withdraws the module (OnModuleState(m, false)) when its
// manifest is active, revokes its token and marks it stopped. It also
// withdraws a module MarkEmbeddedDown marked. An unknown name is a no-op.
func (h *Host) StopEmbedded(name string) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	h.embeddedMu.Lock()
	e := h.embedded[name]
	if e == nil || e.stopped {
		h.embeddedMu.Unlock()
		return
	}
	active, m := e.active, e.manifest
	h.embeddedMu.Unlock()
	if active && h.cfg.OnModuleState != nil {
		if err := h.cfg.OnModuleState(m, false); err != nil {
			h.cfg.Log.Warn("module withdraw failed", "plugin", name, "err", err)
		}
	}
	h.embeddedMu.Lock()
	tok, stop := e.token, e.stopDelivery
	e.token, e.running, e.active, e.stopped, e.stopDelivery = "", false, false, true, nil
	h.embeddedMu.Unlock()
	if stop != nil {
		stop()
	}
	if tok != "" {
		h.cfg.Tokens.Revoke(tok)
	}
}

// isStopping reports whether StopAll has begun.
func (h *Host) isStopping() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopping
}

// embeddedState returns the manifest of the embedded module name and whether
// it is running; ok is false when name is not embedded.
func (h *Host) embeddedState(name string) (m Manifest, running, ok bool) {
	h.embeddedMu.Lock()
	defer h.embeddedMu.Unlock()
	e := h.embedded[name]
	if e == nil {
		return Manifest{}, false, false
	}
	return e.manifest, e.running, true
}

// RefuseEmbedded is ErrEmbedded(name) when name is an embedded module, else
// nil. The plugin commands check it first, so a command that names the
// embedded module answers 409 module_embedded before its own preconditions.
func (h *Host) RefuseEmbedded(name string) error {
	return h.refuseEmbedded(name)
}

// isEmbedded reports whether name is an embedded module.
func (h *Host) isEmbedded(name string) bool {
	_, _, ok := h.embeddedState(name)
	return ok
}

// refuseEmbedded is ErrEmbedded(name) for an embedded module, else nil.
func (h *Host) refuseEmbedded(name string) error {
	if h.isEmbedded(name) {
		return ErrEmbedded(name)
	}
	return nil
}

// embeddedSnapshot is one embedded module as the listing entry points see it.
type embeddedSnapshot struct {
	manifest Manifest
	running  bool
}

// embeddedModules returns the embedded modules sorted by name.
func (h *Host) embeddedModules() []embeddedSnapshot {
	h.embeddedMu.Lock()
	out := make([]embeddedSnapshot, 0, len(h.embedded))
	for _, e := range h.embedded {
		out = append(out, embeddedSnapshot{manifest: e.manifest, running: e.running})
	}
	h.embeddedMu.Unlock()
	slices.SortFunc(out, func(a, b embeddedSnapshot) int { return strings.Compare(a.manifest.Name, b.manifest.Name) })
	return out
}

func embeddedStateName(running bool) string {
	if running {
		return "running"
	}
	return "stopped"
}

// embeddedListEntry is the List entry of an embedded module.
func embeddedListEntry(s embeddedSnapshot) map[string]any {
	return map[string]any{
		"name": s.manifest.Name, "version": s.manifest.Version, "types": []string{},
		"enabled": true, "state": embeddedStateName(s.running), "health": json.RawMessage("{}"),
	}
}

// inspectEmbedded is the Inspect view of an embedded module.
func (h *Host) inspectEmbedded(m Manifest, running bool) map[string]any {
	return map[string]any{
		"name": m.Name, "version": m.Version, "types": []string{},
		"protocol_version": modproto.ProtocolV2, "exec": "", "source_path": "",
		"mail": inspectMail(m.Mail), "enabled": true, "state": embeddedStateName(running),
		"installed_at": "", "socket": h.embeddedSocketPath(m.Name),
		"bundled": true, "permissions": m.Permissions, "capabilities": m.Capabilities,
	}
}
