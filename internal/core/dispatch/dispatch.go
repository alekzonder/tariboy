// Package dispatch binds core command handlers to their execution services.
package dispatch

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/maintenance"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/retention"
	"github.com/alekzonder/tariboy/internal/core/shim"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
	"github.com/alekzonder/tariboy/internal/taskproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type Command = registry.Command[*Ctx]
type Registry = registry.Registry[*Ctx]
type HandlerFunc = registry.HandlerFunc[*Ctx]

func New() *Registry { return registry.New[*Ctx]() }

type Ctx struct {
	Store   *store.Store
	Log     *slog.Logger
	BaseDir string
	Socket  string // daemon unix socket path (for CLI-local composite commands)
	// HTTPAddr is the loopback host:port of the API/WS listener, empty when the
	// daemon runs socket-only. The desktop app reads it from the status payload
	// to build a base URL for a daemon it adopted rather than started.
	HTTPAddr  string
	Version   string
	StartedAt time.Time
	Control   ServiceControl
	// AgentPrograms reports whether a serving module links the named agent
	// program; nil means none does. daemon.status requires such a program on
	// PATH only while it is linked.
	AgentPrograms func(name string) bool
	Mail          *mail.Mail
	Plugins       PluginControl
	// AgentReferences supplies only the destination marker for restore.
	AgentReferences *store.AgentReferences
	BeginRestore    func(context.Context, string) (backup.RestoreGuard, error)
	// Modules is the per-agent data of protocol 2 modules for backup,
	// restore and agent removal; nil outside the daemon means no modules.
	Modules      ModuleData
	Groups       GroupControl
	Operator     string
	Retention    *retention.RetentionAPI
	Maintenance  *maintenance.Service
	TaskServices taskproto.Services
	Schedules    schedulerproto.Services
	// PrepareIteration calls the hook iteration.prepare
	// (plugins.Host.PrepareIteration); the prompt preview asks it for a dry
	// run. handled is false when no module provides the hook; nil outside the
	// daemon means no provider.
	PrepareIteration func(ctx context.Context, req modproto.IterationPrepareRequest) (resp modproto.IterationPrepareResponse, handled bool, err error)
	// Operations runs image and workflow builds in the background; nil
	// outside the daemon.
	Operations *operations.Runner
	// StoreSources pins a build to the selected Stores process.
	StoreSources *storesource.Provider
	// Out and ErrOut are the CLI's output streams, and JSON reports the global
	// --json flag. The CLI sets them for a Local handler, which prints its own
	// output.
	Out, ErrOut io.Writer
	JSON        bool
}

// RunSpec is the create+start request for an agent service.
type RunSpec struct {
	ImageRef          string
	Name              string
	Cwd               string
	Harness           string
	Model             string
	Effort            string
	Interactive       bool
	Env               map[string]string
	Plugins           []string
	IntervalS         int
	TimeoutS          int
	HardTimeoutS      int
	OnTimeout         string
	OnError           string
	MaxIdleIterations int
	AIStallTimeoutS   int
	UserPrompt        string
	MessagesBatch     int
	MessagesMaxQueue  int
	// MailInstantSenders is nil when not set.
	MailInstantSenders       []string
	GoalEnabled              *bool
	GoalWaitCustomerTimeoutS int
	GoalDeliveryCooldownS    int
	Group                    string
	Alias                    string
	Notes                    string
	Color                    string
}

// ErrNoTerminalSession means Attach established that no interactive iteration
// exists; transport failures must not match it.
var ErrNoTerminalSession = errors.New("no interactive session")

// ServiceControl is the daemon-side agent lifecycle, implemented by loop.Manager
// and consumed by the agent.* command handlers.
type ServiceControl interface {
	Run(spec RunSpec) (string, error)
	Start(name string) error
	Stop(name string) error
	Restart(name string) error
	Kill(name string) error
	// Remove tears an agent down in mode. force bypasses the running-guard.
	// RemoveModeRemove deletes the agent and keeps its history (iterations,
	// ai_requests, CONTEXT.md, audit.jsonl); RemoveModeKeep keeps the agents
	// row stopped with all data and drops only image/bin/workdir, so a later
	// up re-provisions in place; RemoveModePurge deletes everything.
	Remove(name string, force bool, mode store.RemoveMode) error
	// Reprovision re-unpacks image into an existing agent's tree (image/bin/workdir)
	// and restarts its loop WITHOUT touching CONTEXT.md, iterations or audit.jsonl.
	// It is the up-side counterpart of a preserving Remove: after a data-preserving
	// down, up calls this to bring the agent back on the (possibly new) image while
	// keeping its history. Passing an image different from the stored one performs
	// the in-place image swap.
	Reprovision(name, image string) error
	Exec(name, prompt string) (string, error)
	LiveState(name string) (string, error)
	Screen(name string) (string, error)
	SendKeys(name, keys string) error
	SendKeysItems(name string, items []shim.KeyItem) error
	// Attach opens a live PTY stream to the agent's running interactive shim,
	// sizing the pane to cols x rows. The returned conn carries raw terminal
	// bytes both ways; ErrNoTerminalSession distinguishes absence from transport errors.
	Attach(name string, cols, rows int) (net.Conn, error)
	// Resize adjusts the running interactive shim's PTY dimensions.
	Resize(name string, cols, rows int) error
	// ExtendIterationTimeout advances a live iteration's persisted timeout and
	// asks its shim to adopt the new hard deadline. A sync failure is reported in
	// the result but does not undo the durable extension.
	ExtendIterationTimeout(name, id string) (IterationTimeoutExtension, error)
}

// IterationTimeoutExtension is the canonical result of extending a running
// iteration. ShimSync is either "success" or "pending".
type IterationTimeoutExtension struct {
	TimeoutDeadline     string
	HardTimeoutDeadline string
	TimeoutExtensions   int
	ShimSync            string
}

// AgentStateControl computes an agent's live state from a row the caller has
// already read, so a list does not read every agent again.
type AgentStateControl interface {
	LiveStatusOf(a agent.Agent) LiveStatus
	// LiveStatuses is LiveStatusOf for a list; it probes every stalled agent
	// at once, so the list waits for one probe timeout at most.
	LiveStatuses(agents []agent.Agent) []LiveStatus
}

// LiveStatus is an agent's live state with the reason for it, when the state
// has one beyond itself, such as a stalled iteration that waits for an agent
// command.
type LiveStatus struct {
	State  string
	Reason string
}

// LoopConfigControl is the live-runtime half of persisted loop settings.
// Command handlers use it when a daemon manager is present so parked engines
// re-read configuration immediately and armed timers are canceled promptly.
type LoopConfigControl interface {
	RefreshLoopConfig(name string)
}

// GoalConfigControl is the live-runtime half of a goal_enabled change: it
// only wakes the engine. The transition itself already wrote
// agent.config_changed in the agent store transaction, so no second event
// may be written here.
type GoalConfigControl interface {
	RefreshGoalConfig(name string)
}

// ModuleData is the daemon's access to the per-agent data of protocol 2
// modules: agent.export for backup, agent.import for restore, and the
// agent_data names of the removal report. The daemon implements it over its
// module host (internal/core/daemon); nil means no modules.
type ModuleData interface {
	backup.ModuleExporter
	backup.ModuleImporter
	// AgentData lists the agent_data of installed and enabled modules.
	AgentData() []store.ModuleData
}

// PluginControl is the daemon-side external-plugin lifecycle, implemented by
// plugins.Host and consumed by the plugin.* command handlers.
type PluginControl interface {
	Install(sourcePath string, grants ...string) (map[string]any, error)
	RemoveForOperator(name string, force bool) error
	// Restart cycles one named plugin's process in place (stop + wait-drain +
	// start from the stored record) without touching any other plugin or the
	// daemon. Consumed by the plugin.restart command handler.
	Restart(name string) error
	// Enable and Disable turn one plugin on or off; the state survives a
	// daemon restart. Both return the plugin's Inspect view. Consumed by the
	// plugin.enable and plugin.disable command handlers.
	Enable(name string) (map[string]any, error)
	Disable(name string) (map[string]any, error)
	List() ([]map[string]any, error)
	Inspect(name string) (map[string]any, error)
	Logs(name string, tail int) ([]string, error)
	PluginRoutes(name string) (map[string]any, error)
	PluginAction(name string, body map[string]any) (map[string]any, error)
}

// GroupControl is the daemon-side group lifecycle, implemented by
// groups.Provisioner and consumed by the group.* command handlers.
type GroupControl interface {
	Create(name, lead string) (map[string]any, error)
	List() ([]map[string]any, error)
	Inspect(name string) (map[string]any, error)
	Remove(name string, volumes bool) error
	Assign(agent, group string) error
	Rename(oldName, newName string) error
	ChangeLead(name, lead string) error
}
