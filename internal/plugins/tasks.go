package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/taskproto"
)

// TasksLaunch is supplied only by the daemon's private startup fixture.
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
	if _, err := h.ensureBundled(ctx, src.Executable, m, false); err != nil {
		h.cfg.Log.Warn("Tasks sibling not installed", "err", err)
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

// verifyTasksLaunch runs in the per-life mint callback, after each backoff.
// Verify the selected installation again, including its immutable version
// files. A failed check issues no token and the same supervisor retries.
func (h *Host) verifyTasksLaunch(ctx context.Context, selected Record) error {
	src := h.tasks.Source
	m := src.Manifest
	r, found, err := h.cfg.Store.Get(m.Name)
	if err != nil || !found || !r.Enabled || !r.Bundled || r.installationID == "" || r.installationID != selected.installationID ||
		r.Version != m.Version || r.Exec != m.Exec || r.ProtocolVersion != m.ProtocolVersion || r.SourcePath != filepath.Dir(src.Executable) {
		return errors.New("tasks installation not selected")
	}
	if removed, err := h.cfg.Store.HasTombstone(m.Name); err != nil || removed {
		return errors.New("tasks installation removed")
	}
	active, ok, err := h.cfg.Store.ActiveVersion(m.Name)
	if err != nil || !ok || active != m.Version {
		return errors.New("inactive Tasks record")
	}
	marker, err := os.ReadFile(filepath.Join(h.dir(m.Name), activeVersionFile))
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
	return func(running bool) error {
		if !running {
			cancel()
			<-done
			return h.moduleServing(rp, m, dir, false)
		}
		if err := h.moduleServing(rp, m, dir, true); err != nil {
			return err
		}
		var ctx context.Context
		ctx, cancel = context.WithCancel(rp.ctx)
		done = make(chan struct{})
		go func() {
			defer close(done)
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
			if !h.confirmTasksAttempt(ctx, rp, life) || status.Ready {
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
	if ctx.Err() != nil || h.serving["tasks"] != rp || h.servingLifetime("tasks") != life {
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
