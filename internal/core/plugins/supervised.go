package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
)

// Only the daemon can select these siblings, before agent or plugin startup.
// All mutable state belongs to one provider across its supervisor restarts.
type supervisedModule struct {
	source     BundledModule
	coreSocket string
	pluginsDir string // populated only for the selected Stores provider
	tasks      *TasksLaunch
	changing   atomic.Bool       // one operator or installer at a time
	exit       <-chan struct{}   // latest child, under Host.mu
	digest     [sha256.Size]byte // first verified sibling, under Host.bundledMu
	calls      *moduleCalls      // current life, under Host.moduleMu
}

// Keep the Tasks display name in operator errors that use it. Other
// diagnostics and command examples use the lowercase plugin identifier.
func supervisedLabel(name string) string {
	if name == "tasks" {
		return "Tasks"
	}
	return name
}

// PrepareAssessments selects the daemon's pinned provider for owner checks
// and declares it before agent reattachment, even if an enabled copy is down.
func (h *Host) PrepareAssessments(ctx context.Context, source BundledModule, coreSocket string) error {
	_, err := h.prepareSupervised(ctx, "assessments", &supervisedModule{source: source, coreSocket: coreSocket})
	return err
}

// PrepareCompose declares the shipped team and onboarding routes before launch.
func (h *Host) PrepareCompose(ctx context.Context, source BundledModule, coreSocket string) error {
	_, err := h.prepareSupervised(ctx, "compose", &supervisedModule{source: source, coreSocket: coreSocket})
	return err
}

// PrepareScheduler selects the verified provider for private calendar services.
func (h *Host) PrepareScheduler(ctx context.Context, source BundledModule, coreSocket string) error {
	_, err := h.prepareSupervised(ctx, "scheduler", &supervisedModule{source: source, coreSocket: coreSocket})
	return err
}

// PrepareGroups selects the verified provider for private group services.
func (h *Host) PrepareGroups(ctx context.Context, source BundledModule, coreSocket string) error {
	_, err := h.prepareSupervised(ctx, "groups", &supervisedModule{source: source, coreSocket: coreSocket})
	return err
}

// PrepareTelegram selects the bundled Telegram provider for private callbacks.
func (h *Host) PrepareTelegram(ctx context.Context, source BundledModule, coreSocket string) error {
	_, err := h.prepareSupervised(ctx, "telegram", &supervisedModule{source: source, coreSocket: coreSocket})
	return err
}

// PrepareStores declares the selected Stores provider and reports whether
// the catalog is enabled at startup.
func (h *Host) PrepareStores(ctx context.Context, source BundledModule, coreSocket string) (bool, error) {
	dir, err := filepath.Abs(h.cfg.PluginsDir)
	if err != nil {
		return false, err
	}
	return h.prepareSupervised(ctx, "stores", &supervisedModule{source: source, coreSocket: coreSocket, pluginsDir: dir})
}

func (h *Host) prepareSupervised(ctx context.Context, name string, p *supervisedModule) (bool, error) {
	src := p.source
	m := src.Manifest
	exec := BundledModulePrefix + name
	if name == "telegram" {
		// Telegram retains its installed filename from protocol 1.
		exec = "tariboy-plugin-telegram"
	}
	if m.Name != name || !m.IsModule() || m.Exec != exec || h.supervised[name] != nil {
		return false, fmt.Errorf("invalid %s declaration", supervisedLabel(name))
	}
	if err := m.Validate(); err != nil {
		return false, err
	}
	if err := checkPermissions(m, true, true); err != nil {
		return false, err
	}
	h.supervised[name] = p
	if h.cfg.ModulesOff {
		h.rebuildMailKinds()
		return false, nil
	}
	h.RegisterBundled(src.Executable, m)
	// A missing sibling is normal in a core-only build. Still announce a
	// previously enabled provider so its required hooks fail closed.
	if _, statErr := os.Lstat(src.Executable); !os.IsNotExist(statErr) {
		if _, err := h.ensureBundled(ctx, src.Executable, m, false); err != nil {
			h.cfg.Log.Warn(supervisedLabel(name)+" sibling not installed", "err", err)
		}
	}
	h.rebuildMailKinds()
	rec, ok, err := h.cfg.Store.Get(m.Name)
	if err != nil || !ok || !rec.Enabled {
		return false, err
	}
	if removed, err := h.cfg.Store.HasTombstone(m.Name); removed || err != nil {
		return false, err
	}
	return true, h.declareSupervised(p.manifest())
}

// An announcement survives crashes and verification failures. Disable and
// remove must be able to withdraw it even before the first successful health.
func (h *Host) declareSupervised(m Manifest) error {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	if h.serving[m.Name] != nil {
		return nil
	}
	if h.cfg.OnModuleState != nil {
		if err := h.cfg.OnModuleState(m, true); err != nil {
			return err
		}
	}
	h.serving[m.Name] = &runningPlugin{manifest: m}
	return nil
}

func (p *supervisedModule) manifest() Manifest {
	m := p.source.Manifest
	m.OperatorDeadlines = nil
	if p.tasks != nil {
		m.OperatorDeadlines = TasksOperatorDeadlines()
	} else if m.Name == "stores" {
		m.OperatorDeadlines = StoresOperatorDeadlines()
	} else if m.Name == "compose" {
		m.OperatorDeadlines = ComposeOperatorDeadlines()
	}
	return m
}

func (h *Host) supervisedUnavailable(name string) bool {
	if h.supervised[name] == nil {
		return false
	}
	if h.cfg.ModulesOff {
		return true
	}
	// Only a confirmed tombstone may drop the required prepare hook.
	// Launch verification will reject an unreadable record.
	removed, err := h.cfg.Store.HasTombstone(name)
	return err == nil && removed
}

func executable(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

func sameManifest(a, b Manifest) bool {
	x, xe := json.Marshal(a)
	y, ye := json.Marshal(b)
	return xe == nil && ye == nil && bytes.Equal(x, y)
}

func (h *Host) verifySibling(ctx context.Context, p *supervisedModule) error {
	src := p.source
	if !executable(src.Executable) || filepath.Base(src.Executable) != src.Manifest.Exec {
		return fmt.Errorf("missing %s sibling executable", supervisedLabel(src.Manifest.Name))
	}
	for _, bin := range src.Manifest.AgentBins {
		if !executable(filepath.Join(filepath.Dir(src.Executable), bin.Exec)) {
			return fmt.Errorf("invalid %s sibling client", supervisedLabel(src.Manifest.Name))
		}
	}
	sum, err := fileSHA256(src.Executable)
	if err != nil {
		return err
	}
	h.bundledMu.Lock()
	digest := p.digest
	h.bundledMu.Unlock()
	if digest != ([sha256.Size]byte{}) {
		if digest != sum {
			return fmt.Errorf("%s sibling changed", src.Manifest.Name)
		}
		return nil
	}
	m, err := readBundledManifest(ctx, src.Executable, true)
	if err != nil {
		return err
	}
	if !sameManifest(m, src.Manifest) {
		return fmt.Errorf("unexpected %s sibling manifest", supervisedLabel(src.Manifest.Name))
	}
	h.bundledMu.Lock()
	defer h.bundledMu.Unlock()
	if p.digest != ([sha256.Size]byte{}) && p.digest != sum {
		return fmt.Errorf("%s sibling changed", src.Manifest.Name)
	}
	p.digest = sum
	return nil
}

// The selected owner can be disabled or have missing files. Both explicit
// removal and installation repair still need its identity and active version.
func (h *Host) verifySupervisedOwner(rec Record) error {
	m := h.supervised[rec.Name].source.Manifest
	if !rec.Bundled || rec.installationID == "" || rec.ProtocolVersion != m.ProtocolVersion || rec.Exec != m.Exec {
		return fmt.Errorf("unverified %s installation", supervisedLabel(m.Name))
	}
	active, ok, err := h.cfg.Store.ActiveVersion(rec.Name)
	if err != nil || !ok || active != rec.Version {
		return fmt.Errorf("inactive %s record", supervisedLabel(m.Name))
	}
	return nil
}

// A crash can leave a verified package in place just before its marker is
// published. Repair only an absent marker, never a conflicting selection.
func (h *Host) repairSupervisedMarker(src BundledModule) error {
	dir := h.dir(src.Manifest.Name)
	if _, err := os.Lstat(filepath.Join(dir, activeVersionFile)); !os.IsNotExist(err) {
		return err
	}
	if err := h.verifySupervisedFiles(src); err != nil {
		return err
	}
	return writeActiveVersion(dir, src.Manifest.Version)
}

// verifySupervisedLaunch runs in the per-life mint callback, after each backoff.
// Verify the selected installation again, including its immutable version
// files. A failed check issues no token and the same supervisor retries.
func (h *Host) verifySupervisedLaunch(ctx context.Context, selected Record) error {
	p := h.supervised[selected.Name]
	src := p.source
	m := src.Manifest
	r, found, err := h.cfg.Store.Get(m.Name)
	if err != nil || !found || !r.Enabled || r.installationID != selected.installationID ||
		r.Version != m.Version || r.SourcePath != filepath.Dir(src.Executable) {
		return fmt.Errorf("%s installation not selected", m.Name)
	}
	if removed, err := h.cfg.Store.HasTombstone(m.Name); err != nil || removed {
		return fmt.Errorf("%s installation removed", m.Name)
	}
	if err := h.verifySupervisedOwner(r); err != nil {
		return err
	}
	path := filepath.Join(h.dir(m.Name), activeVersionFile)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("invalid %s version marker", supervisedLabel(m.Name))
	}
	marker, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(marker)) != m.Version {
		return fmt.Errorf("inactive %s version", supervisedLabel(m.Name))
	}
	if err := h.verifySibling(ctx, p); err != nil {
		return err
	}
	return h.verifySupervisedFiles(src)
}

func (h *Host) verifySupervisedFiles(src BundledModule) error {
	m := src.Manifest
	dir := h.versionDir(m.Name, m.Version)
	for _, path := range []string{h.dir(m.Name), dir} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return fmt.Errorf("invalid %s directory", supervisedLabel(m.Name))
		}
	}
	if _, err := ResolveExec(dir, m.Exec); err != nil {
		return err
	}
	if !executable(filepath.Join(dir, m.Exec)) {
		return fmt.Errorf("missing %s executable", supervisedLabel(m.Name))
	}
	for _, bin := range m.AgentBins {
		if !executable(filepath.Join(dir, bin.Exec)) {
			return fmt.Errorf("invalid installed %s client", supervisedLabel(m.Name))
		}
	}
	if unchanged, err := h.bundledUnchanged(src.Executable, m); err != nil || !unchanged {
		return fmt.Errorf("%s installed files differ from sibling", m.Name)
	}
	return nil
}

// Supervisor serializes these callbacks. Never block its health loop on
// recovery. Cancel and join this poll before the next life reuses the socket.
func (h *Host) supervisedActivation(rp *runningPlugin, m Manifest, dir string) func(bool) error {
	var calls *moduleCalls
	var cancel context.CancelFunc
	var stopParent func() bool
	var done chan struct{}
	return func(running bool) error {
		if !running {
			stopParent()
			cancel()
			if done != nil {
				<-done
			}
			h.drainCalls(m.Name, calls)
			return h.moduleServing(rp, m, dir, false)
		}
		if err := h.moduleServing(rp, m, dir, true); err != nil {
			return err
		}
		p := h.supervised[m.Name]
		var ctx context.Context
		ctx, cancel = context.WithCancel(rp.ctx)
		// The supervisor stays up through manager shutdown. Notify the
		// admitted calls now so they can start their bounded drain.
		h.mu.Lock()
		stopParent = context.AfterFunc(h.rootCtx, cancel)
		h.mu.Unlock()
		calls = &moduleCalls{ctx: ctx, rp: rp, life: h.servingLifetime(m.Name), drained: make(chan struct{})}
		h.moduleMu.Lock()
		p.calls = calls
		h.moduleMu.Unlock()
		if p.tasks != nil {
			done = make(chan struct{})
			go func() {
				defer close(done)
				h.pollTasks(ctx, rp)
			}()
		}
		return nil
	}
}

// A call accepted before withdrawal may still be uploading its body when
// the host would otherwise send module.stop. Count it until the module
// answers. A later life, even of the same supervisor, starts a new count.
type moduleCalls struct {
	rp       *runningPlugin
	ctx      context.Context
	life     <-chan struct{}
	active   int
	sources  sync.WaitGroup // cancellation watchers and Unix dials, admitted under moduleMu
	drained  chan struct{}
	stopping bool
}

// The caller holds moduleMu only for the admission check. The announcement
// and verified lifetime must both still match the original startup poll.
func (h *Host) currentLifeLocked(name string, ctx context.Context, rp *runningPlugin, life <-chan struct{}) bool {
	return life != nil && h.serving[name] == rp && h.servingLifetime(name) == life && ctx.Err() == nil
}

func (h *Host) currentCallsLocked(name string) *moduleCalls {
	c := h.supervised[name].calls
	// Parent cancellation stops polling and delivery via c.ctx. Tools
	// stay admitted until the manager drains and the host stops this run.
	if c == nil || c.stopping || !h.currentLifeLocked(name, c.rp.ctx, c.rp, c.life) {
		return nil
	}
	return c
}

// AgentSocket reserves the current socket and returns its activation context. A nil
// release leaves the gateway's usual socket resolution in place.
func (h *Host) AgentSocket(name string) (string, context.Context, func(), bool) {
	if h.supervised[name] == nil {
		return "", nil, nil, true // ordinary resolution by the gateway
	}
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	c := h.currentCallsLocked(name)
	if c == nil || (name == "stores" && c.ctx.Err() != nil) {
		return "", nil, nil, false
	}
	c.active++
	return h.SocketPath(name), c.ctx, func() {
		h.moduleMu.Lock()
		defer h.moduleMu.Unlock()
		c.active--
		if c.active == 0 && c.stopping {
			close(c.drained)
		}
	}, true
}

// Only the authenticated life with accepted tools retains guarded callbacks
// during daemon shutdown. Operation leases still end at StopOperations.
func (h *Host) HasActiveTools(id Identity) bool {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	p := h.supervised[id.Name]
	if p == nil {
		return false
	}
	c := p.calls
	return c != nil && c.life == id.Lifetime() && c.active > 0
}

func (h *Host) drainCalls(name string, c *moduleCalls) {
	h.moduleMu.Lock()
	c.stopping = true
	active := c.active
	h.moduleMu.Unlock()
	c.sources.Wait() // activation was cancelled before draining, even for an unreleased pin
	if active > 0 {
		// The gateway bounds upload, execution and response writes.
		<-c.drained
	}
	h.moduleMu.Lock()
	if h.supervised[name].calls == c {
		h.supervised[name].calls = nil
	}
	h.moduleMu.Unlock()
}
