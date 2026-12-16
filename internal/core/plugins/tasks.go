package plugins

import (
	"context"
	_ "embed"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/taskproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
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

// PrepareTasks selects and announces the provider before agent loops can
// prepare work. Installation writes the record but starts no supervisor.
// An installed provider stays declared even when its files need repair.
func (h *Host) PrepareTasks(ctx context.Context, launch TasksLaunch) (bool, error) {
	return h.prepareSupervised(ctx, "tasks", &supervisedModule{source: launch.Source, coreSocket: launch.CoreSocket, tasks: &launch})
}

func (h *Host) supervisedTasks(name string) bool { return name == "tasks" && h.supervised[name] != nil }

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

func (h *Host) pollTasks(ctx context.Context, rp *runningPlugin) {
	life := h.servingLifetime("tasks")
	services := taskproto.Services{Call: h.supervised["tasks"].tasks.CallService}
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
	if !h.currentLifeLocked("tasks", ctx, rp, life) {
		return false
	}
	if attempted := h.supervised["tasks"].tasks.Attempted; attempted != nil {
		select {
		case <-attempted:
		default:
			close(attempted)
		}
	}
	return true
}
