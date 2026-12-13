package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/taskproto"
)

// The sibling may only request the privileges and API compiled into the
// host. TestTasksManifestHostContract checks this against its live handlers.
//
//go:embed tasks-manifest.json
var tasksManifest []byte

// TasksManifest returns a fresh declaration pinned to the host version.
// It remains available when an installed executable is missing or damaged.
func TasksManifest(version string) (Manifest, error) {
	m, err := ParseManifest(tasksManifest)
	m.Version = version
	return m, err
}

// TasksOperatorDeadlines returns fresh host rules for verified Tasks.
// Manifests cannot declare these rules.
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

// TasksLaunch is supplied by the daemon before agent startup.
// The declarations come from code. Neither a record nor a manifest on disk
// can opt into this launch path.
type TasksLaunch struct {
	Source        BundledModule
	CoreSocket    string
	BaseDir       string
	WorkflowsDir  string
	CustomerLogin string
	CallService   taskproto.ServiceCallFunc
	Attempted     chan struct{}
	ToolTimeout   time.Duration
}

func (h *Host) supervisedTasks(name string) bool { return h.tasks != nil && name == "tasks" }

// PrepareTasks selects and announces the provider before agent loops can
// prepare work. Installation writes the record but starts no supervisor.
// An installed provider stays declared even when its files need repair.
func (h *Host) PrepareTasks(ctx context.Context, launch TasksLaunch) (bool, error) {
	src := launch.Source
	m := src.Manifest
	if m.Name != "tasks" || !m.IsModule() || m.Exec != BundledModulePrefix+"tasks" {
		return false, errors.New("invalid Tasks declaration")
	}
	if err := m.Validate(); err != nil {
		return false, err
	}
	if err := checkPermissions(m, true, true); err != nil {
		return false, err
	}
	h.tasks = &launch
	if h.cfg.ModulesOff {
		h.rebuildMailKinds()
		return false, nil
	}
	h.RegisterBundled(src.Executable, m)
	// A missing sibling is normal in a core-only build. Still announce a
	// previously enabled provider so its required hooks fail closed.
	if _, statErr := os.Lstat(src.Executable); !os.IsNotExist(statErr) {
		if _, err := h.ensureBundled(ctx, src.Executable, m, false); err != nil {
			h.cfg.Log.Warn("Tasks sibling not installed", "err", err)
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
	return true, h.declareTasks()
}

// An announcement survives crashes and verification failures. Disable and
// remove must be able to withdraw it even before the first successful health.
func (h *Host) declareTasks() error {
	m := h.tasks.Source.Manifest
	m.OperatorDeadlines = TasksOperatorDeadlines()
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

// RetainTasksLinks attaches the links kept by the startup sweep to the
// declaration so it can withdraw them even if no child reaches health.
func (h *Host) RetainTasksLinks(retained map[string]string) {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	rp := h.serving["tasks"]
	if rp == nil {
		return
	}
	dir := h.versionDir(rp.manifest.Name, rp.manifest.Version)
	for _, bin := range rp.manifest.AgentBins {
		if retained[bin.Name] == filepath.Join(dir, bin.Exec) {
			rp.links = append(rp.links, bin.Name)
		}
	}
}

func (h *Host) tasksUnavailable(name string) bool {
	if !h.supervisedTasks(name) {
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

func (h *Host) verifySibling(ctx context.Context) error {
	src := h.tasks.Source
	if !executable(src.Executable) || filepath.Base(src.Executable) != src.Manifest.Exec {
		return errors.New("missing Tasks sibling executable")
	}
	for _, bin := range src.Manifest.AgentBins {
		if !executable(filepath.Join(filepath.Dir(src.Executable), bin.Exec)) {
			return errors.New("invalid Tasks sibling client")
		}
	}
	sum, err := fileSHA256(src.Executable)
	if err != nil {
		return err
	}
	h.bundledMu.Lock()
	digest := h.tasksDigest
	h.bundledMu.Unlock()
	if digest != ([sha256.Size]byte{}) {
		if digest != sum {
			return errors.New("tasks sibling changed")
		}
		return nil
	}
	m, err := readBundledManifest(ctx, src.Executable, true)
	if err != nil {
		return err
	}
	if !sameManifest(m, src.Manifest) {
		return errors.New("unexpected Tasks sibling manifest")
	}
	h.bundledMu.Lock()
	defer h.bundledMu.Unlock()
	if h.tasksDigest != ([sha256.Size]byte{}) && h.tasksDigest != sum {
		return errors.New("tasks sibling changed")
	}
	h.tasksDigest = sum
	return nil
}

// The selected owner can be disabled or have missing files. Both explicit
// removal and installation repair still need its identity and active version.
func (h *Host) verifyTasksOwner(rec Record) error {
	m := h.tasks.Source.Manifest
	if !rec.Bundled || rec.installationID == "" || rec.ProtocolVersion != m.ProtocolVersion || rec.Exec != m.Exec {
		return errors.New("unverified Tasks installation")
	}
	active, ok, err := h.cfg.Store.ActiveVersion(rec.Name)
	if err != nil || !ok || active != rec.Version {
		return errors.New("inactive Tasks record")
	}
	return nil
}

// A crash can leave a verified package in place just before its marker is
// published. Repair only an absent marker, never a conflicting selection.
func (h *Host) repairTasksMarker() error {
	dir := h.dir("tasks")
	if _, err := os.Lstat(filepath.Join(dir, activeVersionFile)); !os.IsNotExist(err) {
		return err
	}
	if err := h.verifyTasksFiles(h.tasks.Source); err != nil {
		return err
	}
	return writeActiveVersion(dir, h.tasks.Source.Manifest.Version)
}

// verifyTasksLaunch runs in the per-life mint callback, after each backoff.
// Verify the selected installation again, including its immutable version
// files. A failed check issues no token and the same supervisor retries.
func (h *Host) verifyTasksLaunch(ctx context.Context, selected Record) error {
	src := h.tasks.Source
	m := src.Manifest
	r, found, err := h.cfg.Store.Get(m.Name)
	if err != nil || !found || !r.Enabled || r.installationID != selected.installationID ||
		r.Version != m.Version || r.SourcePath != filepath.Dir(src.Executable) {
		return errors.New("tasks installation not selected")
	}
	if removed, err := h.cfg.Store.HasTombstone(m.Name); err != nil || removed {
		return errors.New("tasks installation removed")
	}
	if err := h.verifyTasksOwner(r); err != nil {
		return err
	}
	path := filepath.Join(h.dir(m.Name), activeVersionFile)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return errors.New("invalid Tasks version marker")
	}
	marker, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(marker)) != m.Version {
		return errors.New("inactive Tasks version")
	}
	if err := h.verifySibling(ctx); err != nil {
		return err
	}
	return h.verifyTasksFiles(src)
}

func (h *Host) verifyTasksFiles(src BundledModule) error {
	m := src.Manifest
	dir := h.versionDir(m.Name, m.Version)
	for _, path := range []string{h.dir(m.Name), dir} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return errors.New("invalid Tasks directory")
		}
	}
	if _, err := ResolveExec(dir, m.Exec); err != nil {
		return err
	}
	if !executable(filepath.Join(dir, m.Exec)) {
		return errors.New("missing Tasks executable")
	}
	for _, bin := range m.AgentBins {
		if !executable(filepath.Join(dir, bin.Exec)) {
			return errors.New("invalid installed Tasks client")
		}
	}
	if info, err := os.Lstat(filepath.Join(dir, "plugin.json")); err != nil || !info.Mode().IsRegular() {
		return errors.New("invalid Tasks manifest")
	}
	if unchanged, err := h.bundledUnchanged(src.Executable, m); err != nil || !unchanged {
		return errors.New("tasks installed files differ from sibling")
	}
	return nil
}

// Supervisor serializes these callbacks. Never block its health loop on
// recovery. Cancel and join this poll before the next life reuses the socket.
func (h *Host) tasksActivation(rp *runningPlugin, m Manifest, dir string) func(bool) error {
	var cancel context.CancelFunc
	var done chan struct{}
	var calls *taskCalls
	return func(running bool) error {
		if !running {
			cancel()
			<-done
			h.drainTasks(calls)
			return h.moduleServing(rp, m, dir, false)
		}
		if err := h.moduleServing(rp, m, dir, true); err != nil {
			return err
		}
		var ctx context.Context
		ctx, cancel = context.WithCancel(rp.ctx)
		h.mu.Lock()
		parent := h.rootCtx
		h.mu.Unlock()
		stop := context.AfterFunc(parent, cancel)
		calls = &taskCalls{ctx: ctx, rp: rp, life: h.servingLifetime(m.Name), drained: make(chan struct{})}
		h.moduleMu.Lock()
		h.taskCalls = calls
		h.moduleMu.Unlock()
		done = make(chan struct{})
		go func() {
			defer close(done)
			defer stop()
			h.pollTasks(ctx, rp)
		}()
		return nil
	}
}

func (h *Host) pollTasks(ctx context.Context, rp *runningPlugin) {
	life := h.servingLifetime("tasks")
	services := taskproto.Services{Call: h.tasks.CallService}
	for life != nil && ctx.Err() == nil && h.servingLifetime("tasks") == life {
		poll, cancel := context.WithTimeout(ctx, time.Second)
		status, err := services.StartupStatus(poll)
		valid := err == nil && poll.Err() == nil
		cancel()
		if h.servingLifetime("tasks") != life {
			return
		}
		if valid && status.Attempted {
			if !h.confirmTasksAttempt(ctx, rp, life) {
				return
			}
			if status.Ready {
				if h.cfg.AddressMail != nil && len(rp.manifest.Mail.AddressSchemes) > 0 {
					h.runAddressDelivery(ctx, rp.manifest.Name, life)
				}
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-life:
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Recheck the token as well as the announcement. Automatic restarts keep
// the same runningPlugin but have distinct token lifetimes.
func (h *Host) confirmTasksAttempt(ctx context.Context, rp *runningPlugin, life <-chan struct{}) bool {
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	if !h.currentTasksLocked(ctx, rp, life) {
		return false
	}
	if attempted := h.tasks.Attempted; attempted != nil {
		select {
		case <-attempted:
		default:
			close(attempted)
		}
	}
	return true
}

// A call accepted before withdrawal may still be uploading its body when
// the host would otherwise send module.stop. Count it until the module
// answers. A later life, even of the same supervisor, starts a new count.
type taskCalls struct {
	rp       *runningPlugin
	ctx      context.Context
	life     <-chan struct{}
	active   int
	drained  chan struct{}
	stopping bool
}

// The caller holds moduleMu only for the admission check. The announcement
// and verified lifetime must both still match the original startup poll.
func (h *Host) currentTasksLocked(ctx context.Context, rp *runningPlugin, life <-chan struct{}) bool {
	return life != nil && h.serving["tasks"] == rp && h.servingLifetime("tasks") == life && ctx.Err() == nil
}

func (h *Host) currentTaskCallsLocked() *taskCalls {
	c := h.taskCalls
	// Parent cancellation stops polling and delivery via c.ctx. Tools
	// stay admitted until the manager drains and the host stops this run.
	if c == nil || c.stopping || !h.currentTasksLocked(c.rp.ctx, c.rp, c.life) {
		return nil
	}
	return c
}

// AgentSocket reserves the current Tasks socket until release. A nil
// release leaves the gateway's usual socket resolution in place.
func (h *Host) AgentSocket(name string) (string, func(), bool) {
	if !h.supervisedTasks(name) {
		return "", nil, true // ordinary resolution by the gateway
	}
	h.moduleMu.Lock()
	defer h.moduleMu.Unlock()
	c := h.currentTaskCallsLocked()
	if c == nil {
		return "", nil, false
	}
	c.active++
	return h.SocketPath(name), func() {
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
	c := h.taskCalls
	return c != nil && c.life == id.Lifetime() && c.active > 0
}

func (h *Host) drainTasks(c *taskCalls) {
	h.moduleMu.Lock()
	c.stopping = true
	active := c.active
	h.moduleMu.Unlock()
	if active > 0 {
		// The gateway bounds upload, execution and response writes.
		<-c.drained
	}
	h.moduleMu.Lock()
	if h.taskCalls == c {
		h.taskCalls = nil
	}
	h.moduleMu.Unlock()
}
