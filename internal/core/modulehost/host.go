package modulehost

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/safefs"
	"github.com/alekzonder/tariboy/internal/tidy"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// providerKeyEnv lists the real upstream provider API keys the daemon holds in
// its own env solely to forward requests to its in-process AI proxy
// (internal/core/aiproxy). A module subprocess must NEVER see them: a module only
// ever needs the scoped per-request proxy token, and a leaked real key would let
// the module bypass the accounted proxy and reach the provider directly. This is
// the SAME var list the agent-loop runner scrubs (internal/core/loop/runner.go
// BuildEnv), applied here so module isolation is STRUCTURAL, not by-convention.
var providerKeyEnv = []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY"}

// scrubProviderKeys removes upstream keys and private launch settings from
// inherited environments, including manifest inspection.
func scrubProviderKeys(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if bundled.PrivateEnv(key) || slices.Contains(modproto.DaemonAccessEnv, key) || slices.Contains(providerKeyEnv, key) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// ErrHostStopping is returned by Start once StopAll has begun.
var ErrHostStopping = errors.New("module host is stopping")

// ErrNotFound is returned by Inspect for an unknown module.
var ErrNotFound = errors.New("module not found")

// ErrRunning requires the operator to stop the module or request forced removal.
var ErrRunning = errors.New("module is running")

// ErrInvalidName is returned by the name-taking primitives (Remove/Logs/Inspect)
// when name fails the manifest name pattern. This is the primitive-level guard
// that keeps a traversing name (e.g. "../victim") from reaching any filesystem
// operation, regardless of caller — defense in depth alongside the CLI check.
var ErrInvalidName = errors.New("invalid module name")

// checkName is the single choke point every name-taking primitive calls before
// it touches the filesystem or store. It reuses the manifest name pattern via
// ValidName so there is exactly one definition of a legal module name.
func checkName(name string) error {
	if !ValidName(name) {
		return fmt.Errorf("%w: %q (want ^[a-z0-9][a-z0-9_-]*$)", ErrInvalidName, name)
	}
	return nil
}

type HostConfig struct {
	Store        *Store
	Mail         Mailbox
	Tokens       *TokenRegistry
	ModulesDir   string
	DaemonSocket string
	// EmbeddedSocketDir holds sockets of embedded modules and supervised siblings,
	// <dir>/<name>.sock. The daemon sets it to <runtime>/modules: the runtime
	// directory is the socket directory, and the base directory (and with it
	// <modules>/<name>/) may be too long for a socket path. The host creates
	// it with mode 0700. AddEmbedded refuses when it is empty.
	EmbeddedSocketDir string
	Runner            Runner
	Clock             func() time.Time
	After             func(time.Duration) <-chan time.Time
	DrainAfter        func(time.Duration) <-chan time.Time
	// SinkAfter is the sink drainer's fallback timer (default time.After).
	SinkAfter func(time.Duration) <-chan time.Time
	Log       *slog.Logger
	// ModulesOff is the daemon's modules-off mode: StartAll does nothing and
	// Start refuses with ErrModulesOff, so no managed process runs; the
	// commands still work against the stored records.
	ModulesOff bool
	// CoreVersion is the version requires.core is checked against; empty
	// means version.Version.
	CoreVersion string
	// StopReason gives the module.stop reason of a life that StopAll (or the
	// daemon context) ends; nil or "" means modproto.StopReasonStop. The
	// daemon returns handoff while its handoff marker exists.
	StopReason func() string
	// OnModuleState is told, for a protocol 2 module only, that a life serves
	// (running=true, after the handshake and the first health check) and that
	// the module is withdrawn (running=false: disable, remove or a plain stop;
	// before the process is signalled). A crash, a failed health check and a
	// handoff stop (restart, version switch) withdraw nothing: the module
	// stays announced and the next life that serves announces it again.
	// Calls are serialised. An error on true refuses the life: its state
	// becomes "error" with the message, and it is stopped and not restarted.
	OnModuleState func(m Manifest, running bool) error
	// RegisterProgram exposes one agent program of a serving module to agents:
	// name is the program name, target the absolute path of the module's
	// file. WithdrawProgram removes it again when the life ends. Errors are
	// logged; the module keeps running.
	RegisterProgram func(name, target string) error
	WithdrawProgram func(name string)
	// HookTimeout bounds the module.stop hook; zero means
	// modproto.HookTimeout. A test seam.
	HookTimeout time.Duration
	// hookLimits replaces the time limit of iteration.prepare and mail.tidy,
	// by hook name. A test seam of this package.
	hookLimits map[string]time.Duration
	// AddressMail is the mail service the letters to module addresses are
	// delivered from (see WakeAddressDelivery); nil delivers none.
	AddressMail AddressMail
	// AddressAfter is the address delivery's fallback timer (default
	// time.After). A test seam.
	AddressAfter func(time.Duration) <-chan time.Time
	// OnModuleRemoved is told that Remove deleted the record of name. It is
	// not called on Disable, on an upgrade or on a failed install's
	// rollback. The daemon drops the module's mail addresses and limits.
	// Tasks may retry after a cleanup error, including before reinstallation.
	OnModuleRemoved func(name string) error
}

// Host is the registry of running capabilities: it starts a Supervisor per enabled
// module, tracks them concurrency-safely, and drains them all (cancel + wait)
// before the daemon closes the store.
type Host struct {
	graphMu    sync.Mutex
	changes    map[string]moduleChange
	cfg        HostConfig
	supervised map[string]*supervisedModule // fixed before agent or module startup
	mu         sync.Mutex
	// rootCtx parents every module life and background worker; StopAll cancels
	// it through rootCancel. stopping refuses Start and new workers once StopAll
	// has begun, so nothing joins h.wg after its Wait. All three are under mu.
	rootCtx    context.Context
	rootCancel context.CancelFunc
	stopping   bool
	running    map[string]*runningModule
	// draining holds the life stop last took out of running, until a new
	// Start of the name has seen it end; under mu. A Start waits for it, so
	// the host never mistakes its own stopping child for a leftover.
	draining map[string]*runningModule
	wg       sync.WaitGroup

	// wakeMu guards wakes: one buffered signal per module that tells its mail
	// drainer a letter arrived. See WakeModules.
	wakeMu sync.Mutex
	wakes  map[string]chan struct{}

	// bundledMu guards bundled: the registered sources of modules shipped with
	// tariboy, by name. See RegisterBundled.
	bundledMu sync.Mutex
	bundled   map[string]BundledModule

	// moduleMu serialises OnModuleState and the agent program links;
	// serving holds the life whose running=true call was the last accepted,
	// by module name, so a late running=false of an older life is dropped.
	moduleMu sync.Mutex
	serving  map[string]*runningModule

	// embeddedMu guards embedded: the modules the daemon serves in its own
	// process, by name (see AddEmbedded). Taken after moduleMu, never held
	// across OnModuleState.
	embeddedMu sync.Mutex
	embedded   map[string]*embeddedModule

	// addressMu guards addressWakes: the wake signal of every running
	// address delivery goroutine. See WakeAddressDelivery.
	addressMu    sync.Mutex
	addressWakes map[chan struct{}]struct{}

	// mailKinds is the snapshot of the kind rules MailKindRule answers from,
	// and of the hook providers HookProvider answers from, rebuilt by
	// rebuildMailKinds whenever the module set changes. Lock-free.
	mailKinds mailKinds
}

type runningModule struct {
	rec    Record
	ctx    context.Context // the life's context; done once it is stopped
	cancel context.CancelFunc
	mu     sync.Mutex
	token  string
	state  string
	health map[string]any
	// done closes when this instance's supervisor goroutine has fully exited
	// (process stopped, token revoked). Restart waits on it so a fresh instance
	// never contends with the old one for the same socket. Nil until the
	// supervisor goroutine is spawned (a setup-failure path never starts it).
	done    chan struct{}
	initial chan struct{} // first registration or failed attempt
	// stopReason is the module.stop reason of the stop that cancelled this
	// life; "" takes HostConfig.StopReason. Under mu.
	stopReason string
	// manifest and programs are the manifest this life was announced with and
	// the agent programs it registered. Under Host.moduleMu.
	manifest Manifest
	programs []string
	// Supervised removal keeps the announcement until the disable transaction
	// commits, even when the supervisor finishes first. Under Host.moduleMu.
	keepAnnounced bool
	// delivering is set once the address delivery of this run started; it
	// runs until ctx ends, across the lives of the run. Under Host.moduleMu.
	delivering bool
}

// setStopReason records why this life is being stopped.
func (rp *runningModule) setStopReason(reason string) {
	rp.mu.Lock()
	rp.stopReason = reason
	rp.mu.Unlock()
}

func NewHost(cfg HostConfig) *Host {
	if cfg.Runner == nil {
		cfg.Runner = NewExecRunner()
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.DrainAfter == nil {
		cfg.DrainAfter = time.After
	}
	if cfg.SinkAfter == nil {
		cfg.SinkAfter = time.After
	}
	if cfg.AddressAfter == nil {
		cfg.AddressAfter = time.After
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	rootCtx, rootCancel := context.WithCancel(context.Background())
	h := &Host{
		cfg:        cfg,
		changes:    map[string]moduleChange{},
		supervised: map[string]*supervisedModule{},
		rootCtx:    rootCtx,
		rootCancel: rootCancel,
		running:    map[string]*runningModule{},
		draining:   map[string]*runningModule{},
		wakes:      map[string]chan struct{}{},
		bundled:    map[string]BundledModule{},
		serving:    map[string]*runningModule{},
		embedded:   map[string]*embeddedModule{},

		addressWakes: map[chan struct{}]struct{}{},
	}
	// The modules installed before a daemon restart answer for their kinds
	// from the start, with modules on or off.
	h.rebuildMailKinds()
	return h
}

// track registers one background goroutine on h.wg and returns the root
// context it must exit on, or false once StopAll has begun.
func (h *Host) track() (context.Context, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping {
		return nil, false
	}
	h.wg.Add(1)
	return h.rootCtx, true
}

func (h *Host) SocketPath(name string) string {
	if h.supervised[name] != nil && h.cfg.EmbeddedSocketDir != "" {
		return h.embeddedSocketPath(name)
	}
	return filepath.Join(h.cfg.ModulesDir, name, socketFileName)
}

// ErrNotRunning is returned by ModuleRoutes/ModuleAction when the target module
// is installed but not currently in the "running" state.
var ErrNotRunning = errors.New("module not running")

// socketIfRunning returns the module's socket path only when it is running.
func (h *Host) socketIfRunning(name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	if _, running, ok := h.embeddedState(name); ok {
		if !running {
			return "", ErrNotRunning
		}
		return h.embeddedSocketPath(name), nil
	}
	h.mu.Lock()
	rp := h.running[name]
	var st string
	if rp != nil {
		rp.mu.Lock()
		st = rp.state
		rp.mu.Unlock()
	}
	h.mu.Unlock()
	if rp == nil || st != "running" {
		return "", ErrNotRunning
	}
	return h.SocketPath(name), nil
}

// ModuleRoutes forwards to the running module's GET /routes.
func (h *Host) ModuleRoutes(name string) (map[string]any, error) {
	sock, err := h.socketIfRunning(name)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return NewClient(sock).Routes(ctx)
}

// ModuleAction forwards a body to the running module's POST /action (a longer
// timeout because create may hit a slow upstream).
func (h *Host) ModuleAction(name string, body map[string]any) (map[string]any, error) {
	sock, err := h.socketIfRunning(name)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return NewClientWithTimeout(sock, 15*time.Second).Action(ctx, body)
}

func (h *Host) Contributions() ([]Contribution, error) {
	recs, err := h.cfg.Store.List()
	if err != nil {
		return nil, err
	}
	out := []Contribution{}
	for _, rec := range recs {
		// A record shadowed by an embedded module never runs.
		if !rec.Enabled || h.isEmbedded(rec.Name) {
			continue
		}
		active, ok, err := h.cfg.Store.ActiveVersion(rec.Name)
		if err != nil {
			return nil, err
		}
		if !ok || active != rec.Version {
			continue
		}
		manifest, err := LoadManifest(h.versionDir(rec.Name, active))
		if err != nil {
			return nil, err
		}
		if len(manifest.OperatorCommands) == 0 && manifest.Settings == nil {
			continue
		}
		out = append(out, Contribution{
			Name: manifest.Name, Description: manifest.Description,
			Commands: manifest.OperatorCommands, Settings: manifest.Settings,
		})
	}
	return out, nil
}

func (h *Host) ValidateOperatorAction(name, action string, data map[string]any) error {
	if err := checkName(name); err != nil {
		return err
	}
	// The action would reach the embedded module, which a shadowed record's
	// manifest does not describe.
	if err := h.refuseEmbedded(name); err != nil {
		return err
	}
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	active, ok, err := h.cfg.Store.ActiveVersion(name)
	if err != nil {
		return err
	}
	if !ok || active != rec.Version {
		return fmt.Errorf("module %s has no active manifest", name)
	}
	manifest, err := LoadManifest(h.versionDir(name, active))
	if err != nil {
		return err
	}
	return manifest.ValidateOperatorAction(action, data)
}
func (h *Host) dir(name string) string                 { return filepath.Join(h.cfg.ModulesDir, name) }
func (h *Host) versionDir(name, version string) string { return filepath.Join(h.dir(name), version) }
func (h *Host) workdir(name string) string             { return filepath.Join(h.dir(name), workdirName) }
func (h *Host) logPath(name string) string {
	return filepath.Join(h.dir(name), logsDirName, "module.log")
}

// StartAll re-launches every enabled module after a daemon restart and makes
// each disabled marker match its record. A module that is already running is
// left alone. With modules off it does nothing.
func (h *Host) StartAll(ctx context.Context) error {
	recs, err := h.prepare(ctx)
	if err != nil || recs == nil {
		return err
	}
	graph, err := h.declaringModules()
	if err != nil {
		return err
	}
	pending := map[string]Record{}
	for _, rec := range recs {
		if !rec.Enabled {
			continue
		}
		if h.isEmbedded(rec.Name) {
			h.cfg.Log.Warn("module not started: its name belongs to a module of the daemon in this version; reinstall the module under another name",
				"module", rec.Name)
			continue
		}
		pending[rec.Name] = rec
	}
	for _, root := range slices.Sorted(maps.Keys(pending)) {
		order, err := h.dependencyOrder(graph, root)
		if err != nil {
			h.cfg.Log.Warn("module dependency check failed", "module", root, "err", err)
			h.onState(root, "error", map[string]any{"detail": err.Error()})
			continue
		}
		for _, name := range order {
			rec, ok := pending[name]
			if !ok {
				continue
			}
			delete(pending, name)
			if err := h.Start(rec); err != nil {
				h.cfg.Log.Warn("module start failed", "module", rec.Name, "err", err)
			}
		}
	}
	return nil
}

// Prepare does the part of StartAll that starts nothing: it parents later
// lives on ctx, moves packages of the legacy layout into their version
// directory and makes each disabled marker match its record. The daemon calls
// it before it installs the bundled modules, so an install sees the current
// layout, and StartAll after. With modules off it does nothing.
func (h *Host) Prepare(ctx context.Context) error {
	_, err := h.prepare(ctx)
	return err
}

// prepare is Prepare; it returns the records whose package is in place (nil
// with modules off).
func (h *Host) prepare(ctx context.Context) ([]Record, error) {
	if h.cfg.ModulesOff {
		return nil, nil
	}
	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		return nil, ErrHostStopping
	}
	// Derive a cancellable root from ctx. Keep the previous root's cancel in the
	// chain: anything started before still stops with StopAll.
	rootCtx, cancel := context.WithCancel(ctx)
	previous := h.rootCancel
	h.rootCtx, h.rootCancel = rootCtx, func() { cancel(); previous() }
	h.mu.Unlock()
	recs, err := h.cfg.Store.List()
	if err != nil {
		return nil, err
	}
	ready := []Record{}
	for _, rec := range recs {
		if h.prepareRecord(rec) {
			ready = append(ready, rec)
		}
	}
	return ready, nil
}

// Conflicting work on one installation must not prevent startup of another.
func (h *Host) prepareRecord(rec Record) bool {
	release, err := h.reserveLifecycle(rec.Name)
	if err != nil {
		return false
	}
	defer release()
	if h.checkCurrentRecord(rec) != nil {
		return false
	}
	if err := h.migrateLegacyPackage(rec); err != nil {
		h.cfg.Log.Warn("module legacy package migration failed", "module", rec.Name, "err", err)
		return false
	}
	if err := h.syncDisabledMarker(rec); err != nil {
		h.cfg.Log.Warn("module disabled marker not updated", "module", rec.Name, "err", err)
	}
	return true
}

func (h *Host) migrateLegacyPackage(rec Record) error {
	if h.supervised[rec.Name] != nil {
		return nil
	}
	dest := h.versionDir(rec.Name, rec.Version)
	if _, err := os.Stat(dest); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	root := h.dir(rec.Name)
	if _, err := manifestBytes(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, rec.Version+".migrate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if reservedDirName(entry.Name()) || entry.Name() == filepath.Base(tmp) {
			continue
		}
		if err := copyTree(filepath.Join(root, entry.Name()), filepath.Join(tmp, entry.Name())); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	return writeActiveVersion(root, rec.Version)
}

// Start launches and supervises one module. Never returns the module's own
// runtime errors (those become health state); it only fails on setup errors.
func (h *Host) Start(rec Record) error {
	release, err := h.reserveLifecycle(rec.Name)
	if err != nil {
		return err
	}
	defer release()
	return h.start(rec)
}

func (h *Host) start(rec Record) error {
	name := rec.Name
	if err := h.refuseEmbedded(name); err != nil {
		return err
	}
	if h.cfg.ModulesOff {
		return ErrModulesOff
	}
	if h.isStopping() {
		return ErrHostStopping
	}
	if !rec.Enabled {
		return ErrNotFound
	}
	if err := h.checkCurrentRecord(rec); err != nil {
		return err
	}
	return h.launch(rec)
}

// The caller owns the name and has checked the record or staged an install.
func (h *Host) launch(rec Record) error {
	name := rec.Name
	// Reserve the name atomically under the lock (TOCTOU-safe): a concurrent
	// Start(sameName) sees the reservation and bails, so exactly one supervisor
	// ever runs per name. The reservation already carries a usable cancel so
	// StopAll can always cancel it even before the supervisor goroutine exists.
	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		return ErrHostStopping
	}
	if _, ok := h.running[name]; ok {
		h.mu.Unlock()
		return nil // already running or starting
	}
	parent := h.rootCtx
	if h.supervised[name] != nil {
		// StopAll stops these providers explicitly after the manager drains tools.
		parent = context.WithoutCancel(parent)
	}
	ctx, cancel := context.WithCancel(parent)
	rp := &runningModule{rec: rec, ctx: ctx, cancel: cancel, state: "starting", health: map[string]any{}, done: make(chan struct{})}
	rp.initial = make(chan struct{})
	h.running[name] = rp
	// The reservation holds h.wg from here, under mu, so StopAll's Wait can
	// never miss this life; the supervisor goroutine (or fail) releases it.
	h.wg.Add(1)
	h.mu.Unlock()

	// fail releases the reservation (and cancels) on any setup-failure path so a
	// refused/broken module never lingers in the running map.
	fail := func(err error) error {
		h.mu.Lock()
		if h.running[name] == rp {
			delete(h.running, name)
		}
		h.mu.Unlock()
		cancel()
		close(rp.done) // no supervisor runs for this life; a drain wait ends now
		h.clearDraining(name, rp)
		h.wg.Done()
		return err
	}

	sock := h.SocketPath(name)
	if h.supervised[name] != nil && h.cfg.EmbeddedSocketDir != "" {
		if _, err := h.embeddedSocket(name); err != nil {
			return fail(err)
		}
		if err := privateDir(h.cfg.EmbeddedSocketDir); err != nil {
			return fail(err)
		}
	}
	for _, d := range []string{h.dir(name), h.workdir(name), filepath.Dir(h.logPath(name))} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fail(err)
		}
	}
	if err := h.awaitDrain(name); err != nil {
		return fail(err)
	}
	h.evictLeftover(name, sock)

	packageDir := h.packageDir(rec)
	resolved, manifest, identity, err := h.launchManifest(rec, packageDir)
	if err != nil {
		return fail(err)
	}

	if err := h.checkRequirements(manifest); err != nil {
		return fail(err)
	}
	logf, err := os.OpenFile(h.logPath(name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fail(err)
	}
	// Timestamp every captured module log line at the single capture choke point,
	// so each line carries a date+time no matter what the module emits. logtw is
	// flushed (trailing partial line) then logf closed when the life ends below.
	logtw := newTSWriter(logf, h.cfg.Clock)

	// Never pass upstream provider keys to a module. The supervisor adds
	// a fresh module token for each process, including restarts.
	coreSocket := h.cfg.DaemonSocket
	if p := h.supervised[name]; p != nil {
		coreSocket = p.coreSocket
	}
	env := append(scrubProviderKeys(os.Environ()), modproto.ModuleNameEnv+"="+name)
	env = append(env, modproto.ModuleSocketEnv+"="+sock)
	env = append(env, modproto.ModuleWorkdirEnv+"="+h.workdir(name))
	spec := SpawnSpec{
		Name:   name,
		Exec:   resolved, // containment-checked absolute path (never the raw join)
		Dir:    h.workdir(name),
		Socket: sock,
		Env:    append(env, "TARIBOY_DAEMON_SOCKET="+coreSocket),
	}

	if p := h.supervised[name]; p != nil && p.provider.Environment != nil {
		spec.Env = append(spec.Env, p.provider.Environment(rec.installationID)...)
	}

	sup := NewSupervisor(h.supervisorConfig(rp, manifest, identity, spec, packageDir, logtw))

	// A mail-sink module gets the drainer of its inbox.
	h.startDrain(ctx, rec, sock)

	go func() {
		defer h.wg.Done() // the reservation's h.wg.Add above
		// Signal Restart (and any per-instance waiter) that this instance has
		// fully drained. Closed last, after the supervisor has graceful-stopped
		// the process and revoked its token on the way out of sup.Run.
		defer h.clearDraining(name, rp)
		defer close(rp.done)
		defer func() {
			tidy.Log(h.cfg.Log, "module log flush failed", logtw.Flush(), "module", name)
			tidy.Log(h.cfg.Log, "module log close failed", logf.Close(), "module", name)
		}()
		// Defense-in-depth: a panic in the host-side onState path must not crash
		// the daemon. Module process failures are already out-of-process.
		defer func() {
			if r := recover(); r != nil {
				h.cfg.Log.Warn("module supervisor goroutine panicked", "module", name, "panic", r)
				h.onState(name, "error", map[string]any{
					"checked_at": store.FormatTime(h.cfg.Clock()),
					"detail":     fmt.Sprintf("supervisor panic: %v", r),
				})
			}
		}()
		h.awaitProviders(ctx, manifest)
		sup.Run(ctx)
	}()
	return nil
}

func (h *Host) launchManifest(rec Record, packageDir string) (string, Manifest, Identity, error) {
	if p := h.supervised[rec.Name]; p != nil {
		m := p.manifest()
		if err := h.declareSupervised(p.manifest()); err != nil {
			return "", Manifest{}, Identity{}, err
		}
		return filepath.Join(h.versionDir(m.Name, m.Version), m.Exec), m, moduleIdentity(m, true), nil
	}
	// SECURITY (CF-1 containment): resolve the exec through the symlink-safe gate
	// before spawning. Manifest.Validate is string-only and cannot see through
	// symlinks; a same-dir-looking exec (e.g. ok.py -> /bin/sh) must be refused.
	// The module is marked "error" (persisted + system:modules event via onState)
	// and NOT spawned.
	name := rec.Name
	resolved, err := ResolveExec(packageDir, rec.Exec)
	if err != nil {
		h.cfg.Log.Warn("module exec failed containment check; refusing to start",
			"module", name, "exec", rec.Exec, "err", err)
		h.onState(name, "error", map[string]any{
			"checked_at": store.FormatTime(h.cfg.Clock()),
			"detail":     "exec containment: " + err.Error(),
		})
		return "", Manifest{}, Identity{}, err
	}

	manifest, identity, err := lifeManifest(rec, packageDir)
	if err != nil {
		h.cfg.Log.Warn("module manifest unreadable; refusing to start", "module", name, "err", err)
		return "", Manifest{}, Identity{}, err
	}

	return resolved, manifest, identity, nil
}

// Only the dependent supervisor waits. A failed or disabled provider
// leaves its services unavailable until it returns.
func (h *Host) awaitProviders(ctx context.Context, m Manifest) {
	for name := range m.Requires.Modules {
		h.mu.Lock()
		provider := h.running[name]
		h.mu.Unlock()
		if provider == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-provider.done:
		case <-provider.initial:
		}
	}
}

// supervisorConfig is the supervisor configuration of one life of rp. A
// protocol 2 module also gets the stop reason and the serving callback.
func (h *Host) supervisorConfig(rp *runningModule, manifest Manifest, identity Identity, spec SpawnSpec, packageDir string, logw io.Writer) SupervisorConfig {
	name := spec.Name
	p := h.supervised[name]
	trusted := p != nil
	settled := sync.OnceFunc(func() { close(rp.initial) })
	cfg := SupervisorConfig{
		Name: name, Manifest: manifest, Spec: spec,
		Runner: h.cfg.Runner, Client: NewClient(spec.Socket), LogWriter: logw,
		Clock: h.cfg.Clock, After: h.cfg.After, Log: h.cfg.Log,
		OnState: func(state string, health map[string]any) {
			h.onState(name, state, health)
			if state != "running" || !manifest.IsModule() {
				settled()
			}
		},
		MintToken: func() (string, error) {
			if trusted {
				if err := h.processExited(name); err != nil {
					return "", err
				}
				if err := h.verifySupervisedLaunch(rp.ctx, rp.rec); err != nil {
					h.moduleMu.Lock()
					if serving := h.serving[name]; serving != nil {
						h.withdrawPrograms(serving.programs)
						serving.programs = nil
					}
					h.moduleMu.Unlock()
					return "", fmt.Errorf("%s launch verification: %w", name, err)
				}
			}
			if rp.rec.manifestHash != "" {
				if err := verifyApproval(rp.rec, packageDir); err != nil {
					return "", err
				}
			}
			if identity.Approved(modproto.PermUIDisplay) && !h.currentUIApproval(rp.rec) {
				return "", approvalError(name)
			}
			tok, err := h.cfg.Tokens.mint(identity, trusted)
			if err == nil {
				rp.mu.Lock()
				if rp.rec.grants != "" && rp.ctx.Err() != nil {
					rp.mu.Unlock()
					h.cfg.Tokens.Revoke(tok)
					return "", rp.ctx.Err()
				}
				rp.token = tok
				rp.mu.Unlock()
			}
			return tok, err
		},
		RevokeToken: func(tok string) {
			h.cfg.Tokens.Revoke(tok)
			rp.mu.Lock()
			if rp.token == tok {
				rp.token = ""
			}
			rp.mu.Unlock()
		},
		StopReason:  func() string { return h.lifeStopReason(rp) },
		HookTimeout: h.cfg.HookTimeout,
	}
	if trusted {
		cfg.onSpawn = func(done <-chan struct{}) {
			h.mu.Lock()
			p.exit = done
			h.mu.Unlock()
		}
		cfg.OnRunning = h.supervisedActivation(rp, manifest, packageDir)
	} else if manifest.IsModule() {
		var exit <-chan struct{}
		if identity.Approved(modproto.PermUIDisplay) {
			cfg.onSpawn = func(done <-chan struct{}) { exit = done }
		}
		cfg.OnRunning = func(running bool) error {
			m := manifest
			if running && exit != nil {
				m.State.UIActive = h.uiRegistration(rp.rec, exit)
				if m.State.UIActive == nil {
					return ErrNotRunning
				}
			}
			return h.moduleServing(rp, m, packageDir, running)
		}
	}
	if register := cfg.OnRunning; register != nil {
		cfg.OnRunning = func(running bool) error {
			defer settled()
			return register(running)
		}
	}
	return cfg
}

// lifeStopReason is the module.stop reason of rp's stop: the reason of the
// call that stopped it, else HostConfig.StopReason, else stop.
func (h *Host) lifeStopReason(rp *runningModule) string {
	rp.mu.Lock()
	reason := rp.stopReason
	rp.mu.Unlock()
	if reason == "" && h.cfg.StopReason != nil {
		reason = h.cfg.StopReason()
	}
	if reason == "" {
		reason = modproto.StopReasonStop
	}
	return reason
}

// moduleServing tells the daemon that a life of module m serves or ended,
// and registers or withdraws its agent programs. The module is withdrawn
// (OnModuleState false, programs unlinked) only when its life was stopped for
// good: disable, remove or a plain stop. After a crash, a failed health check
// or a handoff stop (restart, version switch) it stays announced, so its
// routes answer 503 module_unavailable until the next life serves and is
// announced again. A call of a life that is no longer the serving one is
// dropped.
func (h *Host) moduleServing(rp *runningModule, m Manifest, packageDir string, running bool) error {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	prev := h.serving[m.Name]
	if running {
		if h.supervised[m.Name] != nil && len(m.API.ServiceRoutes) > 0 ||
			slices.ContainsFunc(m.API.ServiceRoutes, func(route modproto.ServiceRoute) bool { return route.Public }) {
			id := h.servingIdentity(m.Name)
			m.State.ServiceLife, m.State.TrustedService = id.Lifetime(), id.TrustedModule()
			if m.State.ServiceLife == nil {
				return ErrNotRunning
			}
		}
		if h.cfg.OnModuleState != nil {
			if err := h.cfg.OnModuleState(m, true); err != nil {
				// The daemon withdrew the module; so do its programs.
				if prev != nil {
					h.withdrawPrograms(prev.programs)
					delete(h.serving, m.Name)
				}
				return err
			}
		}
		rp.manifest = m
		var programs []string
		if rp.rec.Bundled || h.supervised[m.Name] != nil {
			programs = h.registerPrograms(m, packageDir)
		}
		if prev != nil {
			h.withdrawPrograms(without(prev.programs, programs))
		}
		rp.programs = programs
		h.serving[m.Name] = rp
		if p := h.supervised[m.Name]; p != nil && p.provider.Probe != nil {
			return nil // Only a verified ready life may start address delivery.
		}
		// The letters to the module's addresses go to it while the run lasts;
		// a later life of the same run is woken to deliver what waited.
		if !rp.delivering {
			rp.delivering = true
			h.startAddressDelivery(rp.ctx, m)
		} else {
			h.WakeAddressDelivery()
		}
		return nil
	}
	if prev == rp && !rp.keepAnnounced && h.withdrawn(rp) {
		h.withdrawLocked(m.Name)
	}
	return nil
}

// withdraw withdraws the module name if it is announced: the stop of a
// module for good also covers a module that is down between two lives,
// which no ending life withdraws.
func (h *Host) withdraw(name string) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	h.withdrawLocked(name)
}

// withdrawLocked tells the daemon the announced module name is gone and
// withdraws its programs. The caller holds moduleMu.
func (h *Host) withdrawLocked(name string) {
	rp := h.serving[name]
	if rp == nil {
		return
	}
	delete(h.serving, name)
	if h.cfg.OnModuleState != nil {
		if err := h.cfg.OnModuleState(rp.manifest, false); err != nil {
			h.cfg.Log.Warn("module withdraw failed", "module", name, "err", err)
		}
	}
	h.withdrawPrograms(rp.programs)
}

// withdrawn reports whether rp's life was stopped for good: cancelled with a
// reason other than handoff.
func (h *Host) withdrawn(rp *runningModule) bool {
	return rp.ctx.Err() != nil && h.lifeStopReason(rp) != modproto.StopReasonHandoff
}

// registerPrograms registers the agent programs of m and returns the registered names.
func (h *Host) registerPrograms(m Manifest, packageDir string) []string {
	if h.cfg.RegisterProgram == nil {
		return nil
	}
	var registered []string
	for _, bin := range m.AgentBins {
		_, err := ResolveExec(packageDir, bin.Exec)
		if err == nil {
			err = h.cfg.RegisterProgram(bin.Name, filepath.Join(packageDir, bin.Exec))
		}
		if err != nil {
			h.cfg.Log.Warn("module agent program refused", "module", m.Name, "program", bin.Name, "err", err)
			continue
		}
		registered = append(registered, bin.Name)
	}
	return registered
}

func (h *Host) withdrawPrograms(names []string) {
	if h.cfg.WithdrawProgram == nil {
		return
	}
	for _, name := range names {
		h.cfg.WithdrawProgram(name)
	}
}

// without returns the names of a that are not in b.
func without(a, b []string) []string {
	var out []string
	for _, name := range a {
		if !slices.Contains(b, name) {
			out = append(out, name)
		}
	}
	return out
}

// onState fans a supervisor state change to the live snapshot, the durable
// store, and the daemon log. Repeated idempotent "running" emissions are
// deduped so a healthy module does not spam the log.
func (h *Host) onState(name, state string, health map[string]any) {
	h.mu.Lock()
	rp := h.running[name]
	h.mu.Unlock()
	if rp != nil {
		rp.mu.Lock()
		dup := rp.state == state && state == "running"
		rp.state, rp.health = state, health
		rp.mu.Unlock()
		if dup {
			return
		}
	}
	hb, _ := json.Marshal(health)
	if err := h.cfg.Store.SetState(name, state, string(hb)); err != nil {
		h.cfg.Log.Error("module state persist failed", "module", name, "state", state, "err", err)
	}
	detail, _ := health["detail"].(string)
	h.cfg.Log.Info("module state", "module", name, "state", state, "detail", detail)
}

// Stop cancels the supervisor and removes it from the registry. The per-life
// token is revoked by the supervisor's RevokeToken seam on the exit path.
func (h *Host) Stop(name string) error {
	if err := h.refuseEmbedded(name); err != nil {
		return err
	}
	h.stop(name, modproto.StopReasonStop)
	return nil
}

// stop cancels name's life, if any, with the module.stop reason ("" takes
// HostConfig.StopReason). The supervisor and sink drainer exit on that
// context. A stop for good (an explicit reason other than handoff) withdraws
// the module at once, before its process is signalled.
func (h *Host) stop(name, reason string) *runningModule {
	return h.stopLife(name, reason, false)
}

// stopLife can cancel a process with its normal hook reason while leaving
// the decision to withdraw its routes and programs to the caller.
func (h *Host) stopLife(name, reason string, keepAnnounced bool) *runningModule {
	h.mu.Lock()
	rp := h.running[name]
	delete(h.running, name)
	if rp != nil {
		// A life that already ended is not draining. clearDraining runs after
		// done closes and takes mu, so an entry added here is always removed.
		select {
		case <-rp.done:
		default:
			h.draining[name] = rp
		}
	}
	h.mu.Unlock()
	if rp != nil {
		if keepAnnounced {
			h.moduleMu.Lock()
			rp.keepAnnounced = true
			h.moduleMu.Unlock()
		}
		rp.setStopReason(reason)
		rp.cancel()
		// An approved consumer can outlive the drain deadline.
		if rp.rec.grants != "" {
			rp.mu.Lock()
			h.cfg.Tokens.Revoke(rp.token)
			rp.mu.Unlock()
		}
	}
	if !keepAnnounced && reason != "" && reason != modproto.StopReasonHandoff {
		h.withdraw(name)
	}
	return rp
}

// awaitDrain waits, at most the drain grace, for a stopping life of name
// that this host started, so that life finishes its module.stop hook before a
// new one starts and is never treated as a leftover.
func (h *Host) awaitDrain(name string) error {
	h.mu.Lock()
	prev := h.draining[name]
	h.mu.Unlock()
	if prev == nil {
		return nil
	}
	select {
	case <-prev.done:
	case <-h.cfg.DrainAfter(h.drainGraceFor(name)):
		if h.supervised[name] != nil {
			return fmt.Errorf("previous %s process is still draining", supervisedLabel(name))
		}
		h.cfg.Log.Warn("module start: previous instance did not drain before deadline; starting anyway", "module", name)
	}
	h.clearDraining(name, prev)
	return nil
}

// clearDraining forgets rp as the draining life of name once it has ended.
func (h *Host) clearDraining(name string, rp *runningModule) {
	h.mu.Lock()
	if h.draining[name] == rp {
		delete(h.draining, name)
	}
	h.mu.Unlock()
}

// drainMargin is what the drain wait adds above the worst-case stop of a life.
const drainMargin = 5 * time.Second

// drainGrace bounds how long Restart, a version switch, Disable and Remove
// wait for the previous life's supervisor to exit. It covers the module.stop
// hook (the per-host HookTimeout), the supervisor's StopGrace and a margin, so
// a module that hangs in module.stop and ignores SIGTERM is killed before the
// next life starts on the same socket or its files are removed.
func (h *Host) drainGrace() time.Duration {
	hook := h.cfg.HookTimeout
	if hook <= 0 {
		hook = modproto.HookTimeout
	}
	return hook + defaultStopGrace + drainMargin
}

// Supervised siblings drain accepted tools before module.stop.
func (h *Host) drainGraceFor(name string) time.Duration {
	if p := h.supervised[name]; p != nil {
		return h.drainGrace() + p.provider.ToolTimeout
	}
	return h.drainGrace()
}

// Restart cycles a single named module without disturbing any other module or
// the daemon: it stops the current instance, waits for that instance's
// supervisor goroutine to fully drain (process stopped, token revoked, socket
// released), then starts a fresh instance from the module's stored record. Only
// this one module's process is replaced; sibling supervisors keep running.
//
// A disabled module is not restartable — restart re-launches the process, and a
// disabled module is not meant to run — so it returns an error rather than
// silently enabling one.
func (h *Host) Restart(name string) error {
	release, err := h.reserveLifecycle(name)
	if err != nil {
		return err
	}
	defer release()
	if err := checkName(name); err != nil {
		return err
	}
	if err := h.refuseEmbedded(name); err != nil {
		return err
	}
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	if !rec.Enabled {
		return fmt.Errorf("module %q is disabled; enable it before restart", name)
	}
	if err := h.checkInstalledRequirements(rec); err != nil {
		return err
	}
	// Capture the live instance (if any) BEFORE Stop removes it from the map, so
	// we can wait on its done channel. Stop cancels the supervisor ctx, which
	// unwinds sup.Run (graceful process-group stop + token revoke) and closes done.
	h.mu.Lock()
	rp := h.running[name]
	h.mu.Unlock()
	if rp != nil {
		h.stop(name, modproto.StopReasonHandoff)
		select {
		case <-rp.done:
		case <-h.cfg.DrainAfter(h.drainGraceFor(name)):
			if h.supervised[name] != nil {
				return fmt.Errorf("previous %s process is still draining", supervisedLabel(name))
			}
			h.cfg.Log.Warn("module restart: previous instance did not drain before deadline; starting fresh instance anyway",
				"module", name)
		}
	}
	return h.start(rec)
}

// StopAll gracefully stops every module and waits, so nothing touches the
// store after the daemon closes it. It leaves the embedded modules to their
// own stop: the daemon stops each one (StopEmbedded) after the agents' tools
// sockets close and before the store closes, so an agent's call to it is
// served until then.
// It first refuses new work and cancels the root, so a pending rollback restart
// or watch push exits instead of starting anything; Start returns
// ErrHostStopping from then on.
func (h *Host) StopAll() {
	h.mu.Lock()
	h.stopping = true
	cancel := h.rootCancel
	names := make([]string, 0, len(h.running))
	for n := range h.running {
		names = append(names, n)
	}
	h.mu.Unlock()
	cancel()
	for _, n := range names {
		h.stop(n, "")
	}
	h.wg.Wait()
	// A declared provider can have no serving life to withdraw it.
	if len(h.supervised) > 0 && (h.cfg.StopReason == nil || h.cfg.StopReason() != modproto.StopReasonHandoff) {
		for name := range h.supervised {
			h.withdraw(name)
		}
	}
}

// Install validates+copies a module dir into ModulesDir, records it, and starts it.
// It is an operator install: the module is not bundled, and the install-time
// checks reject a reserved name, a privileged permission, a capability
// conflict and an unmet requires with an api.UserError.
func (h *Host) Install(sourcePath string, grants ...string) (map[string]any, error) {
	return h.install(sourcePath, installOptions{grants: grants})
}

// installOptions tell an install apart: an operator install from a path (the
// zero value) or a bundled install from EnsureBundled.
type installOptions struct {
	grants     []string
	supervised *supervisedModule // verified sibling, selected before supervisors start
	// bundled marks a module shipped with tariboy: it may use privileged
	// fields, and a disabled record of it stays disabled.
	bundled bool
	// enable turns a disabled bundled record on (module enable).
	enable bool
	// sourcePath replaces the recorded source path when set.
	sourcePath string
}

func (h *Host) install(sourcePath string, opts installOptions) (map[string]any, error) {
	// SECURITY: reject the whole source tree if it
	// contains ANY symlink, anywhere (not just the top level). A module package
	// shipping a symlink whose target lies outside the module dir would let a
	// later exec or read escape containment once copied into ModulesDir — this
	// is the install-time defense layer alongside ResolveExec's spawn-time gate.
	if err := checkModuleSource(sourcePath); err != nil {
		return nil, err
	}
	m, hash, err := loadForApproval(sourcePath)
	if err != nil {
		return nil, err
	}
	if err := h.refuseEmbedded(m.Name); err != nil {
		return nil, err
	}
	if opts.supervised != nil && (opts.supervised != h.supervised[m.Name] || !sameManifest(m, opts.supervised.source.Manifest)) {
		return nil, fmt.Errorf("%s manifest changed during installation", m.Name)
	}
	release, err := h.reserveChange(m)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := h.checkInstall(m, opts); err != nil {
		return nil, err
	}
	// From here the record may change, or be rolled back: the kind rules
	// follow whatever the install leaves.
	defer h.rebuildMailKinds()
	prior, err := h.capturePriorInstall(m.Name)
	if err != nil {
		return nil, err
	}
	rec := Record{
		Name: m.Name, Version: m.Version, Types: m.Types, ProtocolVersion: m.ProtocolVersion,
		Exec: m.Exec, SourcePath: sourcePath, Mail: m.Mail, Enabled: true, State: "installed",
		Bundled: opts.bundled,
	}
	if needsApproval(m) {
		rec.manifestHash = hash
		rec.grants = strings.Join(requestedGrants(m), ",")
	}
	if opts.sourcePath != "" {
		rec.SourcePath = opts.sourcePath
	}
	if opts.bundled && !opts.enable && prior.hasRecord {
		rec.Enabled = prior.record.Enabled
	}
	if err := h.placeAndActivate(sourcePath, m, rec, prior, opts.supervised != nil); err != nil {
		return nil, err
	}
	return map[string]any{"name": m.Name, "version": m.Version, "types": m.Types, "installed": true}, nil
}

func (h *Host) placeAndActivate(sourcePath string, m Manifest, rec Record, prior *priorInstall, supervised bool) error {
	if supervised {
		if err := h.drainInstallation(rec.Name, modproto.StopReasonHandoff); err != nil {
			return err
		}
		if !prior.hasRecord {
			rec.installationID = rand.Text()
			if err := h.cfg.Store.createSupervised(rec); err != nil {
				return err
			}
		}
	}
	dest := h.versionDir(m.Name, m.Version)
	if err := placeVersion(sourcePath, dest, m); err != nil {
		return err
	}
	if rec.manifestHash != "" {
		if err := verifyApproval(rec, dest); err != nil {
			return err
		}
	}
	if supervised && !prior.hasRecord {
		return writeActiveVersion(h.dir(rec.Name), rec.Version)
	}
	var err error
	if !rec.Enabled || h.cfg.ModulesOff || supervised {
		err = h.activateStopped(rec, prior)
	} else {
		err = h.activateRunning(rec, prior)
	}
	if err != nil {
		return err
	}
	return h.afterInstall(rec)
}

// makeExecutables gives the exec and every agent bin of a version the
// executable bit; copyTree writes files without it.
func makeExecutables(dest string, m Manifest) error {
	if err := os.Chmod(filepath.Join(dest, m.Exec), 0o700); err != nil {
		return err
	}
	for _, bin := range m.AgentBins {
		if err := os.Chmod(filepath.Join(dest, bin.Exec), 0o700); err != nil {
			return fmt.Errorf("module %s agent bin %s: %w", m.Name, bin.Name, err)
		}
	}
	return nil
}

// activateRunning replaces the running version with rec: it stops the
// previous instance, starts rec and records it as active, rolling back to the
// previous version on failure.
func (h *Host) activateRunning(rec Record, prior *priorInstall) error {
	h.mu.Lock()
	previousRunning := h.running[rec.Name]
	h.mu.Unlock()
	h.stop(rec.Name, modproto.StopReasonHandoff)
	if previousRunning != nil {
		select {
		case <-previousRunning.done:
		case <-h.cfg.DrainAfter(h.drainGraceFor(rec.Name)):
			prior.restart(previousRunning)
			return fmt.Errorf("module %s previous version did not drain before activation deadline", rec.Name)
		}
	}
	if err := h.launch(rec); err != nil {
		prior.restart(nil)
		return err
	}
	h.mu.Lock()
	newRunning := h.running[rec.Name]
	h.mu.Unlock()
	if err := h.activate(rec); err != nil {
		return prior.abort(newRunning, err)
	}
	return nil
}

// activateStopped records rec as active without starting it: a disabled
// record, or any record while modules are off.
func (h *Host) activateStopped(rec Record, prior *priorInstall) error {
	h.stopWait(rec.Name, modproto.StopReasonHandoff)
	if err := h.activate(rec); err != nil {
		if rollbackErr := prior.restore(); rollbackErr != nil {
			err = errors.Join(err, fmt.Errorf("roll back module %s: %w", rec.Name, rollbackErr))
		}
		return err
	}
	return nil
}

// afterInstall makes the disabled marker match the installed record and
// clears a tombstone of its name: an install that passed the checks owns it.
func (h *Host) afterInstall(rec Record) error {
	if err := h.syncDisabledMarker(rec); err != nil {
		return err
	}
	return h.cfg.Store.ClearTombstone(rec.Name)
}

// placeVersion makes dest hold the source tree. An existing version directory
// is immutable, so it must already have the same bytes. A new one appears
// whole, by rename, with the module and agent programs already executable.
func placeVersion(sourcePath, dest string, m Manifest) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	if _, statErr := os.Stat(dest); statErr == nil {
		equal, compareErr := equalTrees(sourcePath, dest)
		if compareErr != nil {
			return compareErr
		}
		if !equal {
			return fmt.Errorf("module %s version %s already exists with different bytes", m.Name, m.Version)
		}
		return makeExecutables(dest, m)
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), m.Version+".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := copyTree(sourcePath, tmp); err != nil {
		return err
	}
	if err := makeExecutables(tmp, m); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// activate records rec as the installed and active version of its module.
func (h *Host) activate(rec Record) error {
	if err := h.cfg.Store.Upsert(rec); err != nil {
		return err
	}
	if err := h.cfg.Store.SetActiveVersion(rec.Name, rec.Version); err != nil {
		return err
	}
	return writeActiveVersion(h.dir(rec.Name), rec.Version)
}

// priorInstall is what an Install replaces: the stored record and active
// version of the module before Install changed them, kept for undoing it.
type priorInstall struct {
	h         *Host
	name      string
	record    Record
	hasRecord bool
	active    string
	hasActive bool
}

func (h *Host) capturePriorInstall(name string) (*priorInstall, error) {
	record, hasRecord, err := h.cfg.Store.Get(name)
	if err != nil {
		return nil, err
	}
	active, hasActive, err := h.cfg.Store.ActiveVersion(name)
	if err != nil {
		return nil, err
	}
	return &priorInstall{h: h, name: name, record: record, hasRecord: hasRecord, active: active, hasActive: hasActive}, nil
}

// removeMarker removes the active-version marker, which may not exist.
func (p *priorInstall) removeMarker() error {
	if err := os.Remove(filepath.Join(p.h.dir(p.name), activeVersionFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// restore puts back the previous record and active version and returns every
// step that failed, so the caller can report them with the cause.
func (p *priorInstall) restore() error {
	s := p.h.cfg.Store
	if !p.hasRecord {
		return errors.Join(s.Delete(p.name), p.removeMarker())
	}
	if p.hasActive {
		return errors.Join(s.Upsert(p.record),
			s.SetActiveVersion(p.name, p.active),
			writeActiveVersion(p.h.dir(p.name), p.active))
	}
	return errors.Join(s.Upsert(p.record), s.ClearActiveVersion(p.name), p.removeMarker())
}

// restart starts the previous version again if it should be running, once the
// instance after has drained, or at once when after is nil. The store is read
// again at that moment, so a later change of the module wins over the restart.
func (p *priorInstall) restart(after *runningModule) {
	if !p.hasRecord || !p.hasActive || !p.record.Enabled {
		return
	}
	h := p.h
	restart := func() {
		active, ok, activeErr := h.cfg.Store.ActiveVersion(p.name)
		record, recordOK, recordErr := h.cfg.Store.Get(p.name)
		if activeErr == nil && recordErr == nil && ok && recordOK &&
			active == p.active && record.Version == p.record.Version && record.Enabled {
			if startErr := h.start(record); startErr != nil && !errors.Is(startErr, ErrHostStopping) {
				h.cfg.Log.Error("restart rolled-back module", "module", p.name, "err", startErr)
			}
		}
	}
	if after == nil {
		restart()
		return
	}
	h.afterDrain(after.done, func(ctx context.Context) {
		// The install itself or another change can still pin the provider.
		for ctx.Err() == nil {
			release, blocked, err := h.tryReserveChange(Manifest{Name: p.name})
			if err == nil {
				defer release()
				restart()
				return
			}
			select {
			case <-blocked:
			case <-ctx.Done():
				return
			}
		}
	})
}

// abort undoes an activation that failed with cause: it stops the new instance
// started, restores the store, and restarts the previous version once started
// has drained. It returns the error Install reports.
func (p *priorInstall) abort(started *runningModule, cause error) error {
	p.h.stop(p.name, modproto.StopReasonHandoff)
	if rollbackErr := p.restore(); rollbackErr != nil {
		cause = errors.Join(cause, fmt.Errorf("roll back module %s: %w", p.name, rollbackErr))
	}
	p.restart(started)
	return cause
}

// afterDrain runs restart once the previous instance has fully exited.
// The wait is tracked on h.wg and gives up when StopAll cancels the root, so a
// rollback never starts a module during shutdown.
func (h *Host) afterDrain(done <-chan struct{}, restart func(context.Context)) {
	ctx, ok := h.track()
	if !ok {
		return
	}
	go func() {
		defer h.wg.Done()
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
		if ctx.Err() == nil {
			restart(ctx)
		}
	}()
}

// RemoveForOperator checks force, stops the module, deletes the row and files, and tells
// OnModuleRemoved once the row is gone. Removing a bundled module writes its
// tombstone, so EnsureBundled does not install it again.
func (h *Host) RemoveForOperator(name string, force bool) error {
	release, err := h.reserveChange(Manifest{Name: name})
	if err != nil {
		return err
	}
	defer release()
	if h.supervised[name] != nil {
		return h.removeSupervised(name, force)
	}
	if err := checkName(name); err != nil {
		return err
	}
	if err := h.refuseEmbedded(name); err != nil {
		return err
	}
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if !force && ok && h.recordEntry(rec)["state"] == "running" {
		return ErrRunning
	}
	// Wait for the process: Remove deletes the files it runs from.
	h.stopWait(name, modproto.StopReasonDisable)
	defer h.rebuildMailKinds()
	if ok && rec.Bundled {
		if err := h.cfg.Store.AddTombstone(name); err != nil {
			return err
		}
	}
	if err := h.cfg.Store.Delete(name); err != nil {
		return err
	}
	if h.cfg.OnModuleRemoved != nil {
		_ = h.cfg.OnModuleRemoved(name)
	}
	return os.RemoveAll(h.dir(name))
}

// List lists the modules by name: the stored records and the embedded
// modules. A record of an embedded module's name is not listed.
func (h *Host) List() ([]map[string]any, error) {
	recs, err := h.cfg.Store.List()
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		if h.isEmbedded(r.Name) {
			continue
		}
		out = append(out, h.recordEntry(r))
	}
	for _, e := range h.embeddedModules() {
		out = append(out, embeddedListEntry(e))
	}
	slices.SortStableFunc(out, func(a, b map[string]any) int {
		return strings.Compare(a["name"].(string), b["name"].(string))
	})
	return out, nil
}

// recordEntry is the List entry of a stored record, with the live state and
// health of its running life.
func (h *Host) recordEntry(r Record) map[string]any {
	state, health := r.State, r.Health
	h.mu.Lock()
	if rp := h.running[r.Name]; rp != nil {
		rp.mu.Lock()
		if rp.state != "" {
			state = rp.state
		}
		if hb, err := json.Marshal(rp.health); err == nil {
			health = string(hb)
		}
		rp.mu.Unlock()
	}
	h.mu.Unlock()
	return map[string]any{
		"name": r.Name, "version": r.Version, "types": r.Types,
		"enabled": r.Enabled, "state": state, "health": json.RawMessage(health),
	}
}

func (h *Host) Inspect(name string) (map[string]any, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if m, running, ok := h.embeddedState(name); ok {
		return h.inspectEmbedded(m, running), nil
	}
	rec, ok, err := h.cfg.Store.Get(name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotFound
	}
	list, err := h.List()
	if err != nil {
		return nil, err
	}
	state := rec.State
	for _, e := range list {
		if e["name"] == name {
			state, _ = e["state"].(string)
		}
	}
	permissions, capabilities := h.moduleDeclarations(rec)
	return map[string]any{
		"name": rec.Name, "version": rec.Version, "types": rec.Types,
		"protocol_version": rec.ProtocolVersion, "exec": rec.Exec, "source_path": rec.SourcePath,
		"mail": inspectMail(rec.Mail), "enabled": rec.Enabled, "state": state,
		"installed_at": rec.InstalledAt, "socket": h.SocketPath(name),
		"bundled": rec.Bundled, "permissions": permissions, "capabilities": capabilities,
	}, nil
}

// inspectMail is the mail section of the Inspect view: the send and receive
// flags, the fields module.inspect answers with. Senders, kinds and address
// schemes stay in the manifest.
func inspectMail(m MailCaps) map[string]any {
	return map[string]any{"send": m.Send, "receive": m.Receive}
}

func (h *Host) Logs(name string, tail int) ([]string, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	if err := h.refuseEmbedded(name); err != nil {
		return nil, err
	}
	if tail <= 0 {
		tail = 200
	}
	f, err := os.Open(h.logPath(name))
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > tail {
			lines = lines[1:]
		}
	}
	return lines, sc.Err()
}

// lifeManifest returns the manifest a life of rec runs under and its token
// identity. A protocol 2 module takes both from the manifest of its
// version directory, because the Record keeps none of the protocol 2 fields.
func lifeManifest(rec Record, packageDir string) (Manifest, Identity, error) {
	if rec.ProtocolVersion != modproto.ProtocolV2 {
		m := manifestFromRecord(rec)
		return m, Identity{Name: rec.Name, Protocol: ProtocolVersion, Bundled: rec.Bundled,
			Send: rec.Mail.Send && m.HasType("mail-source")}, nil
	}
	m, hash, err := loadForApproval(packageDir)
	if err != nil {
		return Manifest{}, Identity{}, err
	}
	identity := moduleIdentity(m, rec.Bundled)
	if rec.manifestHash != "" || needsApproval(m) {
		grants := requestedGrants(m)
		if m.Name != rec.Name || m.Version != rec.Version || hash != rec.manifestHash || strings.Join(grants, ",") != rec.grants {
			return Manifest{}, Identity{}, approvalError(rec.Name)
		}
		identity.approved = grants
		identity.publications, err = m.CompilePublications()
		if err != nil {
			return Manifest{}, Identity{}, err
		}
	}
	identity.Name = rec.Name
	return m, identity, nil
}

// moduleIdentity is the token identity of the protocol 2 module m.
func moduleIdentity(m Manifest, bundled bool) Identity {
	return Identity{Name: m.Name, Protocol: modproto.ProtocolV2, Send: m.HasPermission(modproto.PermMailSend),
		Permissions: m.Permissions, AgentFields: m.AgentFields,
		Senders: m.Mail.Senders, LegacyKeyPrefixes: m.Mail.LegacyKeyPrefixes,
		Events: m.Events, LegacyTables: m.LegacyTables, Kinds: m.Mail.KindNames(),
		AddressSchemes: m.Mail.AddressSchemes, Bundled: bundled}
}

// identityFor builds the token identity of a module (see lifeManifest).
func identityFor(rec Record, packageDir string) (Identity, error) {
	_, identity, err := lifeManifest(rec, packageDir)
	return identity, err
}

func manifestFromRecord(r Record) Manifest {
	return Manifest{Name: r.Name, Version: r.Version, ProtocolVersion: r.ProtocolVersion,
		Types: r.Types, Exec: r.Exec, Mail: r.Mail}
}

// checkModuleSource rejects the whole source tree if it holds a symlink
// (the root included) or any other non-regular file, anywhere.
func checkModuleSource(sourcePath string) error {
	err := safefs.WalkRegular(sourcePath, safefs.WalkOptions{}, func(string, fs.DirEntry, fs.FileInfo) error { return nil })
	var pathErr *safefs.PathError
	if !errors.As(err, &pathErr) {
		return err
	}
	full := filepath.Join(sourcePath, filepath.FromSlash(pathErr.Rel))
	if errors.Is(err, safefs.ErrSymlink) {
		return fmt.Errorf("module source %s contains a symlink (%s); symlinks are not permitted in a module package", sourcePath, full)
	}
	return fmt.Errorf("module source %s contains non-regular file %s", sourcePath, full)
}

// copyTree recursively copies src into dst (files 0600, dirs 0700).
func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	})
}

func equalTrees(a, b string) (bool, error) {
	left, err := treeDigest(a)
	if err != nil {
		return false, err
	}
	right, err := treeDigest(b)
	if err != nil {
		return false, err
	}
	return left == right, nil
}

func treeDigest(root string) (string, error) {
	h := sha256.New()
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(h, filepath.ToSlash(rel)+"\x00"); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeActiveVersion(dir, version string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+activeVersionFile+"-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := io.WriteString(tmp, version+"\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, activeVersionFile))
}

// --- mail-sink delivery ---

// sinkFallbackInterval bounds how long a drainer sleeps without a wake. A
// wake carries new letters; the timer retries failed deliveries.
const sinkFallbackInterval = 5 * time.Second

// sinkBatch is how many open letters one drain pass takes.
const sinkBatch = 50

// Mailbox is the slice of the mail service the host needs: the inbox drain
// of a module principal, with the attempt and dead-letter rules, and the close
// of a delivered letter.
type Mailbox interface {
	DrainBatch(principal string, n int) ([]mail.Letter, error)
	Close(as, id, note string) (mail.Letter, error)
}

// WakeModules signals the drainers of the named modules that a letter
// arrived. The daemon wires it as the mail module wake hook.
func (h *Host) WakeModules(names []string) {
	for _, name := range names {
		select {
		case h.wakeChan(name) <- struct{}{}:
		default:
		}
	}
}

func (h *Host) wakeChan(name string) chan struct{} {
	h.wakeMu.Lock()
	defer h.wakeMu.Unlock()
	ch, ok := h.wakes[name]
	if !ok {
		ch = make(chan struct{}, 1)
		h.wakes[name] = ch
	}
	return ch
}

// startDrain runs the drainer of a mail-sink module's inbox: it delivers each
// open letter to module:<name> at the module's /deliver and closes it as
// delivered. It drains at start, on every wake, and at the latest every
// sinkFallbackInterval to retry failed deliveries; it exits on ctx.
func (h *Host) startDrain(ctx context.Context, rec Record, socket string) {
	if h.cfg.Mail == nil || !rec.Mail.Receive || !manifestFromRecord(rec).HasType("mail-sink") {
		return
	}
	principal := "module:" + rec.Name
	client := NewClient(socket)
	// Take the signal before the first drain so a send in between still
	// leaves a pending wake.
	wake := h.wakeChan(rec.Name)
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		for {
			for ctx.Err() == nil && h.drainOnce(ctx, rec.Name, principal, client) {
			}
			select {
			case <-ctx.Done():
				return
			case <-wake:
			case <-h.cfg.SinkAfter(sinkFallbackInterval):
			}
		}
	}()
}

// drainOnce delivers one batch of open letters to one module. Taking a letter
// counts an attempt, so a letter the module keeps failing is dead-lettered
// after five; a failed delivery stays open for the next pass. It reports
// whether a full batch went through cleanly, so more may be waiting now;
// after a failure the drainer waits instead of spending attempts in a loop.
func (h *Host) drainOnce(ctx context.Context, name, principal string, client *Client) bool {
	letters, err := h.cfg.Mail.DrainBatch(principal, sinkBatch)
	if err != nil {
		h.cfg.Log.Warn("module inbox drain", "module", name, "err", err)
		return false
	}
	clean := true
	for _, l := range letters {
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := client.Deliver(dctx, l)
		cancel()
		if err != nil {
			h.cfg.Log.Warn("module deliver failed", "module", name, "letter", l.ID, "err", err)
			clean = false
			continue
		}
		if _, err := h.cfg.Mail.Close(principal, l.ID, mail.CloseNoteDelivered); err != nil {
			// The letter stays open and is offered again.
			h.cfg.Log.Warn("module delivered letter not closed", "module", name, "letter", l.ID, "err", err)
			clean = false
		}
	}
	return clean && len(letters) == sinkBatch
}
