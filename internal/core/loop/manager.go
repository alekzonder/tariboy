package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentapi"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/agentskills"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/audit"
	"github.com/alekzonder/tariboy/internal/core/backup"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/events"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/core/modulecaps"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/proctree"
	"github.com/alekzonder/tariboy/internal/core/schedule"
	"github.com/alekzonder/tariboy/internal/core/shim"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/telemetry"
	"github.com/alekzonder/tariboy/internal/groupproto"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/schedulerproto"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type ManagerConfig struct {
	// ModuleRoutes returns the handler of module routes for an agent's tools
	// socket and the agent's current iteration id ("" for none); see
	// agentapi.Deps.ModuleRoute. The facade calls it per request. Nil means no
	// modules.
	ModuleRoutes func(agent, iteration string) func(w http.ResponseWriter, r *http.Request, has func(string) bool) bool
	AgentsDir    string
	// RuntimeDir holds the agent sockets. Empty keeps them in each agent
	// directory; the environment is never consulted.
	RuntimeDir string
	// BaseEnv is the baseline environment of iterations and of processes
	// started as an agent. Nil uses
	// the daemon process environment.
	BaseEnv    []string
	ProgramDir func(agent string) (string, error)
	// AdoptPollInterval, AdoptProbeInterval and AdoptProbeTimeout tune how an
	// adopted iteration is watched after a restart. Zero uses the defaults.
	AdoptPollInterval  time.Duration
	AdoptProbeInterval time.Duration
	AdoptProbeTimeout  time.Duration
	ShimBin            string
	ImgStore           *image.Store
	Store              *agent.Store
	Log                *slog.Logger
	Clock              func() time.Time
	DoneGrace          time.Duration
	Spawner            Spawner
	RunnerFactory      func(agent.Agent) IterationRunner
	ConnectShim        func(string) (*shim.Client, error)
	// ReadProcs and StallProbeTimeout are the stall probe seams. Nil uses
	// proctree.Read; zero uses defaultStallProbeTimeout.
	ReadProcs         func(roots []int) ([]proctree.Proc, error)
	StallProbeTimeout time.Duration
	// BeforeRestartLaunch is a test seam invoked before a post-adoption
	// interactive Restart attempts to acquire its launch gate.
	BeforeRestartLaunch func()
	Mail                *mail.Mail
	Deadlines           *schedule.Store
	Schedules           schedulerproto.Services
	Emit                func(events.Event)
	Proxy               ProxyBinder
	GroupServices       groupproto.Services

	// AuditFor returns the shared per-agent audit recorder. Wired by the daemon to
	// its audit.Registry so the daemon Recorder, the engine lifecycle sink, and the
	// runner's log tailer all share one *audit.Log per agent. Nil disables audit.
	AuditFor func(agent string) Recorder
	// RecordCursorUsage persists token counts from a non-interactive cursor
	// stream-json result. Nil leaves those counts unrecorded.
	RecordCursorUsage func(agent, iteration, imageName, imageTag, imageDigest string, usage CursorResultUsage)
	// CodexApproval is passed to RunnerConfig.CodexApproval.
	CodexApproval func() string
	// HasTmuxSession / KillTmuxSession are seams for orphan-session reaping on
	// start (interactive agents). Injectable so tests avoid a real tmux; nil uses
	// the real tmux commands.
	HasTmuxSession  func(session string) bool
	KillTmuxSession func(session string) error
	// Metrics records per-iteration telemetry (spec §14); nil is a valid no-op.
	Metrics *telemetry.Metrics
	// UsageLookup is a best-effort per-iteration token/cost accessor (wired by
	// the daemon to aiproxy.Store.IterationUsage) used for OTel span attributes;
	// nil skips the attributes.
	UsageLookup func(iteration string) (int, int, float64)
	// UsageFlush synchronously persists queued proxy usage before terminal span aggregation.
	UsageFlush func()
	// PrepareImageBridge is injectable for activation boundary tests. Nil uses
	// agentdir.PrepareImageBridge.
	PrepareImageBridge func(string, string, []agentskills.Metadata, agentdir.BridgePlan) error
	// OnIterationClose, if set, is invoked exactly once per finished iteration
	// (every terminal outcome) with (agent, iterationID), after the iteration's
	// final status is persisted. The daemon wires this to gzip the AI-proxy
	// transcript (spec §9/§12) without loop importing aiproxy directly.
	OnIterationClose func(agent, iterationID string)
	// PrepareIteration is passed to RunnerConfig.PrepareIteration: the hook
	// iteration.prepare (modulehost.Host.PrepareIteration).
	PrepareIteration func(context.Context, modproto.IterationPrepareRequest) (modproto.IterationPrepareResponse, bool, error)
	// TidyMail asks mail.tidy (modulehost.Host.TidyMail) to close the agent's
	// letters that are no work of it now, before a wake counts open letters.
	// handled is false when no module provides the hook. An error is logged
	// and the letters are counted as they are.
	TidyMail func(ctx context.Context, agent string) (bool, error)
	// RemoveCheck asks the modules whether an agent may be removed or purged
	// (modulehost.Host.CheckGuardedAgentRemoval): it is called after the agent is read
	// and before its runtime is touched, for the remove and purge modes
	// only. A refusal (Allow false) rejects the removal with its message; an
	// error (a module is unavailable) rejects it unchanged. Nil skips the
	// check.
	RemoveCheck func(ctx context.Context, agent, mode string) (modproto.AgentRemoveCheckResponse, error)
	// BeginRemoval marks the name for conditional mail during teardown.
	BeginRemoval func(context.Context, string) (func(), error)
	// References overrides BeginRemoval and also checks durable owners.
	References *store.AgentReferences
	// PromptHint gives the hint line the prompt writes under a letter
	// (mail.PromptHint); nil writes none.
	PromptHint           func(mail.Letter) string
	ExternalCapabilities modulecaps.ExternalResolver
	// iterationStore overrides Store for terminal-status finalization only
	// (finalizeIteration). Unexported on purpose: it is a test seam for
	// injecting an UpdateIteration failure, not daemon configuration. Unset
	// means Store.
	iterationStore iterationStore
}

type runtime struct {
	engine    *Engine
	cancel    context.CancelFunc
	apiServer *agentapi.Server
}

var errIterationAdopting = errors.New("agent has an adopted running iteration")

type iterationTarget struct {
	id      string
	sock    string
	runtime *runtime
}

// Reattach liveness defaults: adopt polls result.json every
// AdoptPollInterval and probes the shim socket every AdoptProbeInterval,
// giving up after adoptMaxMisses probes.
const (
	defaultAdoptPollInterval  = 200 * time.Millisecond
	defaultAdoptProbeInterval = time.Second
	defaultAdoptProbeTimeout  = time.Second
	adoptMaxMisses            = 3
	shutdownWait              = 10 * time.Second
)

type Manager struct {
	cfg      ManagerConfig
	wg       sync.WaitGroup
	runtimes *agentRuntimes

	// goals holds, per agent, the Goal its latest prepared iteration runs
	// with, until the terminal write of that iteration, whose
	// iteration.finished event carries it, committed. It is memory only: an
	// iteration adopted after a daemon restart ends without a Goal.
	goalsMu sync.Mutex
	goals   map[string]iterationGoal
	// stall holds the per-agent hook commands and stall probe cache.
	stall stallProbes
}

// iterationGoal is the Goal one iteration runs with and when it was read.
type iterationGoal struct {
	iterationID string
	key         string
	readAt      time.Time
}

// ExtendIterationTimeout makes an extension durable before attempting the
// best-effort shim resync. The runner will retry a pending hard-deadline sync,
// so a transient/unavailable shim must not turn a committed extension into an
// API failure.
func (m *Manager) ExtendIterationTimeout(name, id string) (dispatch.IterationTimeoutExtension, error) {
	now := m.cfg.Clock()
	it, err := m.cfg.Store.ExtendIterationTimeout(name, id, now)
	if err != nil {
		return dispatch.IterationTimeoutExtension{}, err
	}
	result := dispatch.IterationTimeoutExtension{
		TimeoutDeadline: *it.TimeoutDeadline, HardTimeoutDeadline: *it.HardTimeoutDeadline,
		TimeoutExtensions: it.TimeoutExtensions, ShimSync: "pending",
	}
	l := agentdir.New(m.cfg.AgentsDir, name).WithRuntime(m.cfg.RuntimeDir)
	if err := shim.Dial(l.ShimSock()).SetHardDeadline(result.HardTimeoutDeadline); err == nil {
		result.ShimSync = "success"
	}
	data := map[string]any{"timeout_deadline": result.TimeoutDeadline,
		"hard_timeout_deadline": result.HardTimeoutDeadline, "timeout_extensions": result.TimeoutExtensions,
		"shim_sync": result.ShimSync}
	if m.cfg.AuditFor != nil {
		if rec := m.cfg.AuditFor(name); rec != nil {
			rec.Record("iteration_timeout_extended", "system", id, data)
		}
	}
	if m.cfg.Emit != nil {
		m.cfg.Emit(events.Event{Agent: name, Type: "iteration_timeout_extended",
			Time: store.FormatTime(now), Data: map[string]any{"id": id, "shim_sync": result.ShimSync}})
	}
	return result, nil
}

// logger is cfg.Log, or the default logger for a Manager built without one.
func (m *Manager) logger() *slog.Logger {
	if m.cfg.Log == nil {
		return slog.Default()
	}
	return m.cfg.Log
}

func NewManager(cfg ManagerConfig) *Manager {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.DoneGrace <= 0 {
		cfg.DoneGrace = defaultDoneGrace
	}
	if cfg.Spawner == nil {
		cfg.Spawner = ExecSpawner{}
	}
	if cfg.AdoptPollInterval <= 0 {
		cfg.AdoptPollInterval = defaultAdoptPollInterval
	}
	if cfg.AdoptProbeInterval <= 0 {
		cfg.AdoptProbeInterval = defaultAdoptProbeInterval
	}
	if cfg.AdoptProbeTimeout <= 0 {
		cfg.AdoptProbeTimeout = defaultAdoptProbeTimeout
	}
	if cfg.HasTmuxSession == nil {
		cfg.HasTmuxSession = tmuxHasSession
	}
	if cfg.KillTmuxSession == nil {
		cfg.KillTmuxSession = tmuxKillSession
	}
	if cfg.ReadProcs == nil {
		cfg.ReadProcs = proctree.Read
	}
	if cfg.StallProbeTimeout <= 0 {
		cfg.StallProbeTimeout = defaultStallProbeTimeout
	}
	if cfg.ConnectShim == nil {
		cfg.ConnectShim = shim.Connect
	}
	m := &Manager{cfg: cfg, runtimes: newAgentRuntimes()}
	return m
}

// noteIterationGoal records the Goal an iteration of agentName runs with, read
// at readAt when its prompt was assembled; key is "" when it has none.
func (m *Manager) noteIterationGoal(agentName, iterationID, key string, readAt time.Time) {
	m.goalsMu.Lock()
	defer m.goalsMu.Unlock()
	if m.goals == nil {
		m.goals = map[string]iterationGoal{}
	}
	m.goals[agentName] = iterationGoal{iterationID: iterationID, key: key, readAt: readAt}
}

// iterationTask is the task iteration of agentName works, as its prompt
// recorded it.
func (m *Manager) iterationTask(agentName, iterationID string) (string, bool) {
	m.goalsMu.Lock()
	defer m.goalsMu.Unlock()
	goal, ok := m.goals[agentName]
	if !ok || goal.iterationID != iterationID {
		return "", false
	}
	return goal.key, true
}

// iterationEnd is the focus the memory holds for iteration of agentName and
// when it was prepared, for the terminal write's iteration.finished event. It
// leaves the entry in place: iterationFinished removes it after the commit.
// An iteration the memory does not hold (adopted after a daemon restart) ends
// without a focus.
func (m *Manager) iterationEnd(agentName, iterationID string) agent.IterationEnd {
	m.goalsMu.Lock()
	defer m.goalsMu.Unlock()
	goal, ok := m.goals[agentName]
	if !ok || goal.iterationID != iterationID {
		return agent.IterationEnd{}
	}
	return agent.IterationEnd{FocusKey: goal.key, PreparedAt: goal.readAt}
}

// agentChanged writes agent.changed for name with the reason: the tasks
// module wakes the Goal reconciler on it. A failed write is logged and
// changes nothing else: the reconciler's ticker catches up.
func (m *Manager) agentChanged(name, reason string) {
	if m.cfg.Store != nil {
		if err := m.cfg.Store.AppendChanged(name, reason); err != nil {
			m.logger().Warn("write agent.changed", "agent", name, "reason", reason, "err", err)
		}
	}
}

// iterationFinished runs after the terminal write of iteration of agentName
// committed: the focus memory forgets the iteration, whose iteration.finished
// event carries its focus from now on. The memory keeps an entry of another
// iteration.
func (m *Manager) iterationFinished(agentName, iterationID string) {
	m.goalsMu.Lock()
	defer m.goalsMu.Unlock()
	if goal, ok := m.goals[agentName]; ok && goal.iterationID == iterationID {
		delete(m.goals, agentName)
	}
}

// focusProxy is the part of the AI proxy that labels an iteration's leases
// (aiproxy.Proxy).
type focusProxy interface {
	SetTaskIfEmpty(key, taskID, epicID string) (int, bool)
	UpdateTask(key, taskID, epicID string) int
}

// runningFocusProxy is the proxy that labels the leases of iteration when it
// is the agent's running iteration as the manager knows it; false otherwise
// or without such a proxy.
func (m *Manager) runningFocusProxy(agentName, iterationID string) (focusProxy, bool) {
	if agentName == "" || iterationID == "" || m.currentIterationID(agentName) != iterationID {
		return nil, false
	}
	proxy, ok := m.cfg.Proxy.(focusProxy)
	return proxy, ok
}

// SetIterationFocus sets the focus of iteration, the running iteration of
// agentName: the labels taskID and epicID on its AI lease when the lease has
// none, then, when exactly one live lease matched, key as its focus key when
// the focus memory holds the iteration without one. It returns the live
// leases the labels call matched (0 for a lease labelled with another task)
// and what it set. Another iteration, or one without a live lease, changes
// nothing.
func (m *Manager) SetIterationFocus(agentName, iterationID, key, taskID, epicID string) (int, modproto.IterationFocusParts) {
	var set modproto.IterationFocusParts
	proxy, ok := m.runningFocusProxy(agentName, iterationID)
	if !ok || taskID == "" {
		return 0, set
	}
	leases, changed := proxy.SetTaskIfEmpty(iterationID, taskID, epicID)
	set.Labels = changed
	if leases != 1 || key == "" {
		return leases, set
	}
	m.goalsMu.Lock()
	defer m.goalsMu.Unlock()
	if goal, ok := m.goals[agentName]; ok && goal.iterationID == iterationID && goal.key == "" {
		goal.key = key
		m.goals[agentName] = goal
		set.Key = true
	}
	return leases, set
}

// ClearIterationFocus takes back the parts of the focus of iteration, the
// running iteration of agentName: Labels empties the labels of its live
// leases, Key empties its focus key. It returns what it cleared; another
// iteration clears nothing.
func (m *Manager) ClearIterationFocus(agentName, iterationID string, parts modproto.IterationFocusParts) modproto.IterationFocusParts {
	var cleared modproto.IterationFocusParts
	proxy, ok := m.runningFocusProxy(agentName, iterationID)
	if !ok {
		return cleared
	}
	if parts.Labels {
		cleared.Labels = proxy.UpdateTask(iterationID, "", "") > 0
	}
	if parts.Key {
		m.goalsMu.Lock()
		defer m.goalsMu.Unlock()
		if goal, ok := m.goals[agentName]; ok && goal.iterationID == iterationID && goal.key != "" {
			goal.key = ""
			m.goals[agentName] = goal
			cleared.Key = true
		}
	}
	return cleared
}

// reapOrphanSessions kills any agent-named tmux session that has no live
// iteration to adopt and no running-status iteration in the store. A tmux session
// only ever exists for an interactive incarnation, so a session with no live
// iteration is always an orphan — independent of the agent's CURRENT interactive
// flag (which may have since flipped, as in the manager jam). Such a leftover
// survives retention pruning and daemon restarts and would otherwise block every
// future iteration with a duplicate-session error. adopting names agents whose
// live iteration is being re-adopted.
func (m *Manager) reapOrphanSessions(agents []agent.Agent, adopting map[string][]<-chan struct{}) {
	for _, a := range agents {
		if _, beingAdopted := adopting[a.Name]; beingAdopted {
			continue
		}
		if !m.cfg.HasTmuxSession(a.Name) {
			continue
		}
		killed, err := killOrphanSession(m.cfg.Store, m.cfg.KillTmuxSession, a.Name)
		if err != nil {
			m.cfg.Log.Warn("reap orphan tmux session", "agent", a.Name, "err", err)
			continue
		}
		if !killed {
			continue
		}
		m.cfg.Log.Info("reaped orphan tmux session", "agent", a.Name)
		if m.cfg.AuditFor != nil {
			if rec := m.cfg.AuditFor(a.Name); rec != nil {
				rec.Record("session_reaped", "system", "", map[string]any{"reason": "orphan_no_running_iteration"})
			}
		}
	}
}

func (m *Manager) runnerFor(ag agent.Agent) IterationRunner {
	if m.cfg.RunnerFactory != nil {
		return m.cfg.RunnerFactory(ag)
	}
	return NewShimRunner(RunnerConfig{
		GroupServices: m.cfg.GroupServices,
		AgentsDir:     m.cfg.AgentsDir, RuntimeDir: m.cfg.RuntimeDir, BaseEnv: m.cfg.BaseEnv, ProgramDir: m.cfg.ProgramDir, ShimBin: m.cfg.ShimBin,
		ImgStore: m.cfg.ImgStore, Store: m.cfg.Store, Spawner: m.cfg.Spawner, Clock: m.cfg.Clock,
		DoneGrace: m.cfg.DoneGrace, Logger: m.cfg.Log, Mail: m.cfg.Mail, Proxy: m.cfg.Proxy, AuditFor: m.cfg.AuditFor,
		RecordCursorUsage: m.cfg.RecordCursorUsage, CodexApproval: m.cfg.CodexApproval,
		PrepareIteration: m.cfg.PrepareIteration, TidyMail: m.cfg.TidyMail, GoalRead: m.noteIterationGoal,
		PromptHint:   m.cfg.PromptHint,
		WakeMessages: func(agent string) { m.WakeAgents([]string{agent}, WakeMessage) },
		HookCommands: m.noteHookCommands,
	})
}

// refreshShims rewrites each agent's bin shims against the running daemon's
// skill scripts. Disabled agents are included — they may be enabled later and
// must find a working client then. One unwritable agent dir is logged and
// skipped: daemon startup is not a place to die over a single directory.
//
// Each agent validates its own capability-owned direct scripts before changing
// its shims, so a missing script skips that agent without blocking the fleet.
func (m *Manager) refreshShims(agents []agent.Agent) map[string]bool {
	failed := make(map[string]bool)
	for _, a := range agents {
		l := agentdir.New(m.cfg.AgentsDir, a.Name)
		if err := agentdir.WriteShims(l, a); err != nil {
			failed[a.Name] = true
			m.cfg.Log.Error("refresh agent shims", "agent", a.Name, "err", err)
		}
	}
	return failed
}

// StartAll reattaches live iterations and starts every persisted-running agent.
// An agent that owns a live iteration has its engine start deferred until the
// adoption completes, so we never launch a second concurrent shim for it.
func (m *Manager) StartAll(ctx context.Context) error {
	cctx, cancel := context.WithCancel(ctx)
	m.runtimes.setBase(cctx, cancel)
	agents, err := m.cfg.Store.List()
	if err != nil {
		return err
	}
	// Repoint every agent's bin shims at this daemon's client before anything
	// can run: they were written once at provision time with an absolute path
	// to the then-current release, so an upgraded daemon would otherwise keep
	// serving agents frozen (and flag-incompatible) client scripts.
	shimRefreshFailed := m.refreshShims(agents)

	live, err := agentdir.ListLive(m.cfg.AgentsDir, m.cfg.RuntimeDir)
	if err != nil {
		return err
	}
	// Map each agent to the adoption(s) that must finish before its engine may
	// start. A single agent normally owns at most one live iteration.
	owners := make(map[string]string, len(agents))
	for _, a := range agents {
		owners[a.Name] = a.ModuleView().Incarnation
	}
	adopting := map[string][]<-chan struct{}{}
	for _, li := range live {
		if owner := owners[li.Agent]; owner != "" {
			adopting[li.Agent] = append(adopting[li.Agent], m.adopt(cctx, li, owner))
		}
	}
	// An unfinished iteration keeps running across the restart, and its harness
	// reaches the daemon ONLY through the per-agent tools socket — including
	// i-am-done. Binding it here, after adoption has registered the live
	// iteration and before anything waits on that adoption, is what breaks the
	// deadlock: the engine's start is deferred until the iteration ends, the
	// iteration cannot end without i-am-done, and i-am-done needs this socket.
	// A disabled agent (iteration launched by hand) never gets an engine at all,
	// so for it this is the only bind there will ever be.
	m.bindLiveToolsSockets(agents, adopting)
	m.reapOrphanSessions(agents, adopting)
	for _, a := range agents {
		if shimRefreshFailed[a.Name] {
			continue
		}
		if dones, ok := adopting[a.Name]; ok {
			m.startAfter(cctx, a.Name, owners[a.Name], dones)
			continue
		}
		if !a.Enabled {
			continue
		}
		if err := m.startAgent(a); err != nil {
			m.cfg.Log.Error("reattach start", "agent", a.Name, "err", err)
		}
	}
	return nil
}

// bindLiveToolsSockets binds the tools socket of every agent that owns a live
// iteration, independently of whether its engine will start. A failure is
// logged and not fatal: an enabled agent's start() binds the same path and
// fails loudly there, while for a disabled one there is nothing else to fail.
func (m *Manager) bindLiveToolsSockets(agents []agent.Agent, adopting map[string][]<-chan struct{}) {
	for _, a := range agents {
		if _, live := adopting[a.Name]; !live {
			continue
		}
		l := agentdir.New(m.cfg.AgentsDir, a.Name).WithRuntime(m.cfg.RuntimeDir)
		release, err := m.runtimes.lockAgent(m.runtimes.baseContext(), a.Name)
		if err == nil {
			_, err = m.bindToolsSocketLocked(a, l)
			release()
		}
		if err != nil {
			m.cfg.Log.Error("bind agent tools socket for live iteration",
				"agent", a.Name, "sock", l.Sock(), "err", err)
		}
	}
}

// bindToolsSocketLocked returns the one server that owns the agent's tools
// socket, binding and serving it on first call. Re-binding a path that is
// already served would unlink the live socket file and leave its listener
// serving an orphan (agentapi.Listen removes the path before binding), so every
// caller goes through here instead of calling Listen itself. The agent's
// lifecycle gate must be held: it keeps two binds of one path apart.
func (m *Manager) bindToolsSocketLocked(ag agent.Agent, l agentdir.Layout) (*agentapi.Server, error) {
	if srv := m.runtimes.toolsServer(ag.Name); srv != nil {
		return srv, nil
	}
	srv := m.newToolsAPIServer(ag, l)
	ln, err := srv.Listen(l.Sock())
	if err != nil {
		return nil, err
	}
	m.runtimes.registerToolsServer(ag.Name, srv)
	go func() {
		if err := srv.ServeListener(ln); err != nil {
			m.cfg.Log.Error("tools socket serve", "agent", ag.Name, "err", err)
		}
	}()
	return srv, nil
}

// currentIterationID resolves the iteration a tools call belongs to. The engine
// is authoritative while it runs one; otherwise the live iteration being
// adopted answers, so a harness that outlived a daemon restart is still
// recognized as the caller of its own iteration and can close it.
func (m *Manager) currentIterationID(name string) string {
	return m.runtimes.currentIterationID(name)
}

// BeginRestore runs under the destination's removal marker. Keep neither
// the gate nor a database connection across the replacement or server drain.
func (m *Manager) BeginRestore(ctx context.Context, name string) (backup.RestoreGuard, error) {
	unlock, err := m.runtimes.lockAgent(ctx, name)
	if err != nil {
		return backup.RestoreGuard{}, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return backup.RestoreGuard{}, err
	}
	rt, release, busy := m.runtimes.reserveRestore(name)
	if busy != nil {
		return backup.RestoreGuard{Busy: busy}, nil
	}
	return backup.RestoreGuard{
		Release: release,
		Committed: func() {
			shutdownAgentAPIs(m.logger(), m.runtimes.retireRestored(name, rt))
		},
	}, nil
}

// beginIterationUse admits a worker before its first side effect. A restore
// that won admission may have kept the same agent name and iteration ID.
func (m *Manager) beginIterationUse(ctx context.Context, name, incarnation string) (func(), error) {
	release, err := m.runtimes.beginUse(ctx, name)
	if err != nil {
		return nil, err
	}
	ag, err := m.cfg.Store.Get(name)
	if err == nil && ag.ModuleView().Incarnation != incarnation {
		err = store.ErrAgentChanged
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// startAfter starts an agent's engine only once every pending adoption for it
// has finished (or the manager is shutting down), serializing reattach so a
// freshly started engine does not race the adopted iteration's shim.
func (m *Manager) startAfter(ctx context.Context, name, incarnation string, dones []<-chan struct{}) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for _, d := range dones {
			select {
			case <-d:
			case <-ctx.Done():
				return
			}
		}
		// If a restore followed the last adoption, wait outside the gate.
		finish, err := m.runtimes.beginUse(ctx, name)
		if err != nil {
			return
		}
		defer finish()
		release, err := m.runtimes.lockAgent(ctx, name)
		if err != nil {
			return
		}
		defer release()
		ag, err := m.cfg.Store.Get(name)
		if err != nil {
			m.cfg.Log.Error("reattach load agent", "agent", name, "err", err)
			return
		}
		if !ag.Enabled || ag.ModuleView().Incarnation != incarnation {
			return
		}
		if err := m.start(ag); err != nil {
			m.cfg.Log.Error("reattach start", "agent", name, "err", err)
			return
		}
		rt, restart := m.runtimes.pendingRestart(name)
		if restart && ag.Interactive && rt != nil {
			rt.engine.triggerGuarded("", func() (func(), bool) {
				if m.cfg.BeforeRestartLaunch != nil {
					m.cfg.BeforeRestartLaunch()
				}
				return m.acquireRestartLaunch(name, incarnation)
			})
		}
	}()
}

// acquireRestartLaunch linearizes a post-adoption interactive launch with
// Stop through the agent's lifecycle gate. The caller holds the returned
// release function until the engine has created the iteration and is ready to
// enter its runner. Image activation runs inside it, so the lifecycle gate is
// taken before the image store lock, as everywhere else.
func (m *Manager) acquireRestartLaunch(name, incarnation string) (func(), bool) {
	release, err := m.runtimes.lockAgent(m.runtimes.baseContext(), name)
	if err != nil {
		return nil, false
	}
	ag, err := m.cfg.Store.Get(name)
	if err != nil || ag.ModuleView().Incarnation != incarnation || !m.runtimes.takeRestart(name) || !ag.Enabled {
		release()
		if err != nil {
			m.cfg.Log.Error("reattach restart load agent", "agent", name, "err", err)
		}
		return nil, false
	}
	return release, true
}

// adopt waits for a live iteration's result.json and records the outcome. If the
// shim socket stops answering Status probes and no result.json ever appears (a
// SIGKILLed shim leaves a stale shim.sock), the iteration is classified
// terminally as harness_error and the stale socket is removed. The returned
// channel is closed once adoption finishes.
func (m *Manager) adopt(ctx context.Context, li agentdir.LiveIteration, incarnation string) <-chan struct{} {
	done := make(chan struct{})
	release, err := m.beginIterationUse(ctx, li.Agent, incarnation)
	if err != nil {
		m.logger().Warn("skip adoption", "agent", li.Agent, "err", err)
		close(done)
		return done
	}
	m.runtimes.beginAdoption(li)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			m.runtimes.endAdoption(li)
			release()
			close(done)
		}()
		l := agentdir.New(m.cfg.AgentsDir, li.Agent).WithRuntime(m.cfg.RuntimeDir)
		w := iterationWatcher{
			store: m.cfg.Store, clock: m.cfg.Clock, log: m.cfg.Log, agent: li.Agent, id: li.ID,
			resultPath: li.ResultPath, shimSock: li.ShimSock, poll: m.cfg.AdoptPollInterval,
			doneGrace: m.cfg.DoneGrace, rpcTimeout: m.cfg.AdoptProbeTimeout,
			probe: &livenessProbe{every: m.cfg.AdoptProbeInterval, maxMisses: adoptMaxMisses},
		}
		res, err := w.watch(ctx)
		switch {
		case err != nil:
			// Shutdown: the iteration stays running for the next daemon.
		case res.stale:
			m.recordStaleAdoption(l, li, incarnation)
		default:
			m.recordAdopted(l, li, incarnation, res.result)
		}
	}()
	return done
}

// iterationStore is the narrow slice of *agent.Store that terminal-status
// finalization needs. It exists so a failing terminal CAS can be injected
// (ManagerConfig.iterationStore); every other call site keeps using the
// concrete store.
type iterationStore interface {
	GetIteration(agentName, id string) (agent.Iteration, error)
	FinalizeRunningIteration(it agent.Iteration, end agent.IterationEnd, incarnation string) (bool, error)
}

// iterations returns the store used for terminal-status finalization.
func (m *Manager) iterations() iterationStore {
	if m.cfg.iterationStore != nil {
		return m.cfg.iterationStore
	}
	return m.cfg.Store
}

// errIterationLookup marks a finalizeIteration failure that happened while
// reading the iteration, before anything on disk or in the store was touched.
var errIterationLookup = errors.New("read iteration")

// finalizeIteration commits a terminal status for one running iteration and
// drops its shim.sock as a single all-or-nothing step. It reports whether the
// terminal status was committed and whether the row was already terminal
// before cleanup began.
//
// Two facts pull the order in opposite directions. The iteration's status is
// what every observer polls, so the socket must be gone *before* the terminal
// status becomes visible — otherwise a finished iteration still exposes a
// shim.sock nobody serves. But agentdir.ListLive recognises an iteration to
// re-classify only by a present shim.sock, so a *failed* status write must
// leave that marker on disk — otherwise the row stays "running" forever,
// hasRunningIteration stays true, and the orphaned tmux session is never
// reaped. No ordering of two independent operations satisfies both; removing
// first and restoring the marker when the write fails satisfies both, and is
// why all three call sites go through here instead of ordering the pair
// themselves.
//
// The removal stays inside the "still running" guard: the shim socket is
// per-agent, not per-iteration, so once this iteration is terminal the file at
// that path may already belong to the agent's next iteration.
func (m *Manager) finalizeIteration(
	l agentdir.Layout,
	agentName, id, incarnation string,
	apply func(*agent.Iteration),
) (committed, terminalBeforeCleanup bool, err error) {
	it, err := m.iterations().GetIteration(agentName, id)
	if err != nil {
		return false, false, fmt.Errorf("%w: %v", errIterationLookup, err)
	}
	if it.Status != agent.IterationRunning {
		return false, true, nil
	}
	apply(&it)
	logCleanup(m.cfg.Log, "remove shim.sock before terminal status", os.Remove(l.ShimSock()), "agent", agentName, "id", id)
	committed, err = m.iterations().FinalizeRunningIteration(it, m.iterationEnd(agentName, id), incarnation)
	if err != nil {
		// Roll the marker back so adoption can retry this iteration. A plain
		// file is enough: ListLive only stats the path, adoption's probe of a
		// non-socket fails exactly like a dead shim, and every shim removes a
		// leftover before binding (internal/core/shim/shim.go).
		if f, cerr := os.OpenFile(l.ShimSock(), os.O_CREATE|os.O_WRONLY, 0o600); cerr == nil {
			logCleanup(m.cfg.Log, "close shim.sock marker", f.Close(), "agent", agentName, "id", id)
		} else {
			m.cfg.Log.Error("restore shim.sock marker after failed terminal status",
				"agent", agentName, "id", id, "err", cerr)
		}
		return false, false, err
	}
	return committed, false, nil
}

// terminalHarnessError shapes an iteration into the harness_error outcome used
// when a shim disappears without ever writing a result.
func (m *Manager) terminalHarnessError(it *agent.Iteration) {
	ec := -1
	it.Status = agent.IterationHarnessError
	it.EndedAt = store.FormatTime(m.cfg.Clock())
	it.ExitCode = &ec
}

// recordAdopted persists a completed adopted iteration from its result.json.
func (m *Manager) recordAdopted(l agentdir.Layout, li agentdir.LiveIteration, incarnation string, res shim.IterationResult) {
	var status agent.IterationStatus
	committed, _, err := m.finalizeIteration(l, li.Agent, li.ID, incarnation, func(it *agent.Iteration) {
		it.Status = Classify(res.ExitCode, it.DoneFlag, it.TimeoutTriggeredAt != nil, res.TerminationReason == "hard_timeout")
		ec, cpu, mem := recordedExitCode(m.cfg.Log, it.Status, res.ExitCode, li.Agent, li.ID), res.CPUMs, res.MemPeakKB
		it.EndedAt = store.FormatTime(m.cfg.Clock())
		it.ExitCode, it.CPUMs, it.MemPeakKB = &ec, &cpu, &mem
		status = it.Status
	})
	if err != nil && !errors.Is(err, errIterationLookup) {
		m.cfg.Log.Error("record adopted iteration: status not committed, shim.sock kept for re-adoption",
			"agent", li.Agent, "id", li.ID, "status", status, "err", err)
	}
	if !committed {
		return
	}
	if m.cfg.Proxy != nil {
		m.cfg.Proxy.RevokeIteration(li.ID)
	}
	m.iterationFinished(li.Agent, li.ID)
	m.cfg.Log.Info("adopted live iteration", "agent", li.Agent, "id", li.ID, "status", status)
}

// recordStaleAdoption terminally classifies an iteration whose shim vanished
// without ever writing result.json (harness_error, exit_code=-1) and removes the
// stale shim.sock so reattach cannot spin on it forever.
func (m *Manager) recordStaleAdoption(l agentdir.Layout, li agentdir.LiveIteration, incarnation string) {
	committed, terminalBeforeCleanup, err := m.finalizeIteration(l, li.Agent, li.ID, incarnation, m.terminalHarnessError)
	switch {
	case err == nil && terminalBeforeCleanup:
		// Already terminal, yet ListLive still offered this iteration — so the
		// socket outlived a committed status. Drop it (as this function always
		// did) or reattach spins on it forever. Safe here specifically because
		// adoption gates the agent's next iteration: no newer shim can own the
		// per-agent socket path while we are adopting.
		logCleanup(m.cfg.Log, "remove stale shim.sock", os.Remove(l.ShimSock()), "agent", li.Agent, "id", li.ID)
	case err != nil && !errors.Is(err, errIterationLookup):
		m.cfg.Log.Error("record stale adoption: status not committed, shim.sock kept for re-adoption",
			"agent", li.Agent, "id", li.ID, "err", err)
	}
	if committed && m.cfg.Proxy != nil {
		m.cfg.Proxy.RevokeIteration(li.ID)
	}
	if committed {
		m.iterationFinished(li.Agent, li.ID)
	}
	m.cfg.Log.Warn("adopted iteration abandoned: shim not responding", "agent", li.Agent, "id", li.ID)
}

// Run keeps the per-agent gate through required assignment so Start cannot
// race it. Only provisioning needs the global image lock.
func (m *Manager) Run(spec dispatch.RunSpec) (string, error) {
	if spec.Name == "" {
		spec.Name = agent.GenerateName(rand.New(rand.NewSource(rand.Int63())))
	}
	if !agent.ValidName(spec.Name) {
		return "", fmt.Errorf("invalid agent name %q: must match ^[a-z0-9][a-z0-9_-]*$", spec.Name)
	}
	ctx := m.runtimes.baseContext()
	if spec.Group != "" {
		if !agent.ValidName(spec.Group) {
			return "", fmt.Errorf("invalid group name %q", spec.Group)
		}
		if _, err := m.cfg.GroupServices.Snapshot(ctx); err != nil {
			return "", err
		}
		release, err := m.runtimes.lockAgent(ctx, spec.Name)
		if err != nil {
			return "", err
		}
		defer release()
	}
	if err := m.cfg.ImgStore.WithStoreLock(func() error { return m.run(spec) }); err != nil {
		return "", err
	}
	if spec.Group != "" {
		if err := m.assignRunGroup(ctx, spec.Name, spec.Group); err != nil {
			m.runtimes.locksFor(spec.Name).failedAssignments.Add(1)
			return spec.Name, fmt.Errorf("agent %q created stopped. Verify or assign group %q before starting. %w", spec.Name, spec.Group, err)
		}
	}
	return spec.Name, nil
}

func (m *Manager) assignRunGroup(ctx context.Context, name, group string) error {
	a, err := m.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	member := groupproto.Member{Name: name, Incarnation: a.ModuleView().Incarnation}
	s, err := m.cfg.GroupServices.Assign(ctx, group, member)
	if err != nil {
		return err
	}
	if groups.Membership(s, name, member.Incarnation).Name != group {
		return modproto.ModuleUnavailable("groups")
	}
	return nil
}

func (m *Manager) run(spec dispatch.RunSpec) error {
	ref, err := image.ParseRef(spec.ImageRef)
	if err != nil {
		return err
	}
	archive, err := m.cfg.ImgStore.ArchiveBytes(ref)
	if err != nil {
		return fmt.Errorf("image %s: %w", ref.String(), err)
	}
	man, err := image.ValidatePortableArchiveContract(archive, ref, m.imageCapabilityResolver())
	if err != nil {
		return fmt.Errorf("image %s: %w", ref.String(), err)
	}
	name := spec.Name
	ok, err := m.cfg.Store.Exists(name)
	if err != nil {
		return fmt.Errorf("check agent %q exists: %w", name, err)
	}
	if ok {
		return fmt.Errorf("agent %q already exists", name)
	}
	resolvedCapabilities, err := m.resolveRunCapabilities(spec.Capabilities, man)
	if err != nil {
		return err
	}
	ag := newRunAgent(spec, name, ref, man, resolvedCapabilities)
	l := agentdir.New(m.cfg.AgentsDir, name)
	if err := agentdir.Provision(l, ag, m.cfg.ImgStore, ref); err != nil {
		return err
	}
	return m.cfg.Store.Create(ag)
}

// resolveRunCapabilities returns the capability set of a new agent. Schema v2 is exact:
// capabilities are image content, never an implicit core union or a runtime
// override. Schema v1 keeps its historical precedence.
func (m *Manager) resolveRunCapabilities(requested []string, man image.Manifest) ([]string, error) {
	if !image.IsLegacyV1(man) || len(requested) == 0 {
		requested = nil
		for _, p := range man.Capabilities {
			requested = append(requested, p.Name)
		}
	}
	if !image.IsLegacyV1(man) {
		return modulecaps.ValidateExplicit(requested, m.imageCapabilityResolver())
	}
	modulesDir := filepath.Join(filepath.Dir(m.cfg.ImgStore.Dir), "modules")
	return modulecaps.ResolveWithExternal(requested, modulehost.ResolveInstalled(modulesDir))
}

// newRunAgent is the stopped agent row a run spec creates, with defaults for
// the settings the spec leaves unset.
func newRunAgent(spec dispatch.RunSpec, name string, ref image.Ref, man image.Manifest, resolvedCapabilities []string) agent.Agent {
	harnessType, model, effort, env := pick(spec.Harness, "", "claude"), spec.Model, spec.Effort, spec.Env
	if image.IsLegacyV1(man) {
		harnessType = pick(spec.Harness, man.Harness.Type, "claude")
		model = pick(spec.Model, man.Harness.Model, "")
		effort = pick(spec.Effort, man.Harness.Effort, "")
		env = mergeEnv(man.Env, spec.Env)
	}
	if env == nil {
		env = map[string]string{}
	}
	goalEnabled := true
	if spec.GoalEnabled != nil {
		goalEnabled = *spec.GoalEnabled
	}
	return agent.Agent{
		Name: name, ImageRef: ref.String(), ImageDigest: man.Digest,
		Cwd: spec.Cwd, HarnessType: harnessType,
		Model: model, Effort: effort,
		Interactive: spec.Interactive || ref == image.BareRef, Enabled: false,
		IntervalS: spec.IntervalS, TimeoutS: spec.TimeoutS, HardTimeoutS: spec.HardTimeoutS,
		OnTimeout: pick(spec.OnTimeout, "restart"), OnError: pick(spec.OnError, "restart"),
		MaxIdleIterations: spec.MaxIdleIterations,
		AIStallTimeoutS:   spec.AIStallTimeoutS,
		UserPrompt:        spec.UserPrompt,
		Env:               env, Capabilities: resolvedCapabilities,
		MessagesBatch: orDefault(spec.MessagesBatch, 10), MessagesMaxQueue: orDefault(spec.MessagesMaxQueue, 100),
		MailInstantSenders:       spec.MailInstantSenders,
		GoalEnabled:              goalEnabled,
		GoalWaitCustomerTimeoutS: orDefault(spec.GoalWaitCustomerTimeoutS, 300),
		GoalDeliveryCooldownS:    orDefault(spec.GoalDeliveryCooldownS, 60),
		Alias:                    spec.Alias, Notes: spec.Notes, Color: spec.Color,
	}
}

func orDefault(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// newToolsAPIServer builds the per-agent tools server; see toolsFacade.
func (m *Manager) newToolsAPIServer(ag agent.Agent, l agentdir.Layout) *agentapi.Server {
	return agentapi.NewServer(toolsFacade{
		agent: ag.Name, cfg: &m.cfg, iterations: m, status: m, goals: m, loop: m, groups: m,
	}.deps(ag, l))
}

// startAgent is start under the agent's lifecycle gate.
func (m *Manager) startAgent(ag agent.Agent) error {
	release, err := m.runtimes.lockAgent(m.runtimes.baseContext(), ag.Name)
	if err != nil {
		return err
	}
	defer release()
	current, err := m.cfg.Store.Get(ag.Name)
	if err != nil {
		return err
	}
	if current.ModuleView().Incarnation != ag.ModuleView().Incarnation {
		return store.ErrAgentChanged
	}
	return m.start(current)
}

// start registers and launches the agent's engine, or wakes the live one. The
// caller holds the agent's lifecycle gate.
func (m *Manager) start(ag agent.Agent) error {
	rt, err := m.runtimes.forStart(ag.Name)
	if err != nil {
		return err
	}
	if err := m.cfg.Store.ClearError(ag.Name); err != nil {
		return err
	}
	if err := m.cfg.Store.StartResetIdle(ag.Name); err != nil {
		return err
	}
	if rt != nil {
		// The runtime is still live (e.g. Start after Stop, where the engine
		// goroutine survived). The stale halt reason is cleared and a fresh idle
		// budget granted above (reset the idle-stop boundary + clear stale idle
		// status); wake the parked engine so a re-enable is picked up now, not
		// on some future timer.
		rt.engine.Wake(WakeStart)
		return nil
	}
	agName := ag.Name
	l := agentdir.New(m.cfg.AgentsDir, ag.Name).WithRuntime(m.cfg.RuntimeDir)
	engine := NewEngine(ag, m.cfg.Store, m.runnerFor(ag), m.cfg.Log, m.cfg.Clock)
	engine.automatic = &m.runtimes.locksFor(ag.Name).automatic
	if m.cfg.ImgStore != nil {
		engine.SetBeforeLaunch(m.activatePendingImage)
	}
	engine.beginUse = func(ctx context.Context) (func(), error) {
		return m.beginIterationUse(ctx, agName, engine.incarnation)
	}
	engine.metrics = m.cfg.Metrics
	engine.usageLookup = m.cfg.UsageLookup
	engine.usageFlush = m.cfg.UsageFlush
	if m.cfg.Emit != nil {
		engine.SetEmit(m.cfg.Emit)
	}
	if m.cfg.AuditFor != nil {
		engine.SetAudit(func(typ, source, iterationID string, data map[string]any) {
			if rec := m.cfg.AuditFor(agName); rec != nil {
				rec.Record(typ, source, iterationID, data)
			}
		})
	}
	engine.SetOnIterationClose(func(agentName, iterationID string) {
		// A stale kill is idempotent only while the recovered iteration is
		// unwinding. Once that iteration has closed, retaining its marker would
		// incorrectly make future Kill calls against an idle or stopped agent
		// succeed forever.
		m.runtimes.clearStaleKill(agentName, iterationID)
		if m.cfg.OnIterationClose != nil {
			m.cfg.OnIterationClose(agentName, iterationID)
		}
	})
	engine.SetIterationCompleted(m.iterationFinished)
	engine.SetIterationEnd(m.iterationEnd)

	// Bind the per-agent tools socket SYNCHRONOUSLY before launching the loop.
	// The harness reaches the daemon (loop done, context, messages, ...) only
	// through this socket; if the bind fails and we started the loop anyway, the
	// harness would run with no control plane and every iteration would silently
	// end in no_i_am_done. So a bind failure fails the start loudly and rolls the
	// agent back out of "running" instead of degrading in the dark. An early bind
	// from boot reconciliation is taken over here rather than replaced.
	apiSrv, err := m.bindToolsSocketLocked(ag, l)
	if err != nil {
		m.cfg.Log.Error("bind agent tools socket", "agent", ag.Name, "sock", l.Sock(), "err", err)
		if serr := m.cfg.Store.SetError(ag.Name, "bind tools socket failed"); serr != nil {
			m.cfg.Log.Error("rollback agent state", "agent", ag.Name, "err", serr)
		}
		return fmt.Errorf("bind agent tools socket %s: %w", l.Sock(), err)
	}

	ectx, cancel := context.WithCancel(m.runtimes.baseContext())
	if m.cfg.Mail != nil {
		engine.SetMessagePeek(func() (bool, error) {
			release, err := engine.beginUse(ectx)
			if err != nil {
				return false, err
			}
			defer release()
			return m.peekMessages(agName)
		})
	}
	m.runtimes.install(ag.Name, &runtime{engine: engine, cancel: cancel, apiServer: apiSrv})
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		engine.Run(ectx)
	}()
	if m.cfg.Mail != nil {
		// Nudge the freshly launched engine so a mail-capable agent (peek
		// installed above) that already has open letters drains
		// them now instead of waiting on some unrelated future publish. This is
		// the common entry point for a fresh Run, Start, and every reattach path
		// (StartAll's direct start and startAfter's post-adoption start), so one
		// call here covers all of them. The engine's WakeMessage handler is a
		// no-op unless the agent iterates and hasPending(), so this is harmless for
		// interval-only or currently-empty agents.
		engine.Wake(WakeMessage)
	}
	return nil
}

// peekMessages reports whether the agent has open letters, after mail.tidy
// closed the ones that are no work of it now.
func (m *Manager) peekMessages(agentName string) (bool, error) {
	m.tidyMail(agentName)
	n, err := m.cfg.Mail.OpenCount(agentName)
	return n > 0, err
}

// tidyMail asks mail.tidy to close the agent's letters that are no work of
// it now, before the peek counts them; a failure is logged (tidyMail) and
// the letters are counted as they are.
func (m *Manager) tidyMail(agentName string) {
	tidyMail(context.Background(), m.cfg.TidyMail, m.cfg.Log, agentName)
}

// Start is the master enable: it turns the whole agent on. It records
// Enabled=true, registers/wakes the loop engine, and — for an interactive agent
// — launches an iteration so the tmux/PTY session comes up (an interactive agent
// has no autonomous tick to spin one, so it would otherwise park at idle with no
// session to attach to).
// emitState tells live listeners (the agent states socket) that name's state
// may have changed, so the UI refetches it instead of polling often.
func (m *Manager) emitState(name string) {
	if m.cfg.Emit != nil {
		m.cfg.Emit(events.Event{Agent: name, Type: "state", Time: store.FormatTime(m.cfg.Clock())})
	}
}

func (m *Manager) Start(name string) error {
	return m.enable(name, modproto.ChangedStart, "")
}

// Keep the lookup, enable and trigger together so an old Start or Restart
// cannot bind or queue a launch on the other side of a restore.
func (m *Manager) enable(name, reason, incarnation string) error {
	release, err := m.runtimes.lockLaunch(m.runtimes.baseContext(), name)
	if err != nil {
		return err
	}
	defer release()
	if _, err := m.runtimes.forStart(name); err != nil && !errors.Is(err, errIterationAdopting) {
		return err
	}
	ag, err := m.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	if incarnation != "" && ag.ModuleView().Incarnation != incarnation {
		return store.ErrAgentChanged
	}
	ag.Enabled = true
	if err := m.cfg.Store.Update(ag); err != nil {
		return err
	}
	if reason == modproto.ChangedStart {
		m.emitState(name)
	}
	m.agentChanged(name, reason)
	if m.runtimes.markRestartIfAdopting(name, reason == modproto.ChangedRestart && ag.Interactive) {
		return nil
	}
	if err := m.start(ag); err != nil {
		return err
	}
	if ag.Interactive {
		_, err = m.execLocked(name, "")
	}
	return err
}

// Stop is the master disable: it turns the whole agent off. It records
// Enabled=false FIRST (so a killed iteration is not relaunched — the engine's
// reload sees the master switch off and parks), wakes the engine to repark, then
// kills any in-flight iteration / interactive session. Kill is best-effort: an
// enabled-but-idle agent has nothing to kill.
func (m *Manager) Stop(name string) error {
	return m.stop(name, false, "")
}

func (m *Manager) stop(name string, restart bool, incarnation string) error {
	// Keep the same owner across Kill and a possible re-enable. Neither can
	// hold the lifecycle gate through the shim call.
	finish, restoring := m.runtimes.tryUse(name)
	if restoring != nil {
		return fmt.Errorf("agent %q is being restored", name)
	}
	defer finish()
	// The lifecycle gate linearizes Stop with a post-adoption Restart launch:
	// either Stop cancels the pending launch, or the launch has created its
	// iteration row and the Kill below finds it.
	lock := m.runtimes.lockAgent
	if restart {
		lock = m.runtimes.lockLaunch
	}
	release, err := lock(m.runtimes.baseContext(), name)
	if err != nil {
		return err
	}
	ag, err := m.cfg.Store.Get(name)
	if err != nil {
		release()
		return err
	}
	if incarnation != "" && ag.ModuleView().Incarnation != incarnation {
		release()
		return store.ErrAgentChanged
	}
	ag.Enabled = false
	if err := m.cfg.Store.Update(ag); err != nil {
		release()
		return err
	}
	if rt := m.runtimes.stopRuntime(name); rt != nil {
		rt.engine.Wake(WakeStop)
	}
	release()
	m.emitState(name)
	m.agentChanged(name, modproto.ChangedStop)
	// Stop must finish even when the kill fails; an idle agent has nothing to kill.
	if err := m.killRetryingNotStarted(name); err != nil && !errors.Is(err, errNoIteration) {
		m.logger().Warn("kill iteration while stopping agent", "agent", name, "err", err)
	}
	if restart {
		return m.enable(name, modproto.ChangedRestart, "")
	}
	return nil
}

// killRetryingNotStarted retries Kill for a bounded interval while the shim
// answers that its harness does not exist yet (nothing was stopped). Stop
// runs it so a stop that races the launch still ends the iteration.
func (m *Manager) killRetryingNotStarted(name string) error {
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := m.Kill(name)
		var rpcErr *shim.RPCError
		if err == nil || !errors.As(err, &rpcErr) || rpcErr.Message != shimHarnessNotStarted ||
			!time.Now().Before(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// shimHarnessNotStarted is the shim's Kill refusal before the harness exists.
const shimHarnessNotStarted = "harness not started yet"

// RefreshLoopConfig asks a live engine to discard its timer and reload the
// persisted settings. A stopped or not-yet-started agent has nothing to wake.
func (m *Manager) RefreshLoopConfig(name string) {
	m.agentChanged(name, modproto.ChangedConfig)
	m.wakeEngineConfig(name)
}

// RefreshGoalConfig asks a live engine to reload the persisted settings
// without writing agent.changed: a goal_enabled transition already wrote
// agent.config_changed in the agent store transaction.
func (m *Manager) RefreshGoalConfig(name string) {
	m.wakeEngineConfig(name)
}

func (m *Manager) wakeEngineConfig(name string) {
	if rt := m.runtimes.runtime(name); rt != nil {
		rt.engine.Wake(WakeConfig)
	}
}

func (m *Manager) Restart(name string) error {
	return m.stop(name, true, "")
}

// WakeAgents wakes the named running engines. Used by the bus publish hook, the
// scheduler and the scripts result path to nudge affected agents.
func (m *Manager) WakeAgents(agents []string, kind WakeKind) {
	for _, engine := range m.runtimes.engines(agents) {
		engine.Wake(kind)
	}
}

func (m *Manager) Kill(name string) error {
	client, target, err := m.currentShimClient(name)
	if err != nil {
		if target.runtime != nil {
			l := agentdir.New(m.cfg.AgentsDir, name).WithRuntime(m.cfg.RuntimeDir)
			return m.recoverStaleKill(name, target.id, target.runtime, l, err)
		}
		if m.runtimes.staleKill(name) != "" {
			return nil
		}
		return err
	}
	l := agentdir.New(m.cfg.AgentsDir, name).WithRuntime(m.cfg.RuntimeDir)
	if err := client.Kill(); err != nil {
		if target.runtime == nil {
			return err
		}
		var rpcErr *shim.RPCError
		if errors.As(err, &rpcErr) {
			return err
		}
		return m.recoverStaleKill(name, target.id, target.runtime, l, err)
	}
	return nil
}

// recoverStaleKill finalizes an iteration whose shim cannot be contacted. It
// cancels only that iteration, so its normal loop remains able to launch again.
func (m *Manager) recoverStaleKill(name, id string, rt *runtime, l agentdir.Layout, rpcErr error) error {
	release, err := m.beginIterationUse(m.runtimes.baseContext(), name, rt.engine.incarnation)
	if errors.Is(err, store.ErrAgentChanged) {
		return nil // the old target is gone, including its right to unlink the socket
	}
	if err != nil {
		return err
	}
	defer release()
	// Same finalizer as the adoption paths, so a failing store leaves the same
	// state everywhere: status still "running" and the shim.sock marker on disk
	// for a later adoption to retry. Before, this path alone kept the socket by
	// never reaching the removal, while the adoption paths dropped it.
	committed, terminalBeforeCleanup, err := m.finalizeIteration(l, name, id, rt.engine.incarnation, m.terminalHarnessError)
	switch {
	case errors.Is(err, errIterationLookup):
		return fmt.Errorf("kill shim for %q: %w", name, rpcErr)
	case err != nil:
		return fmt.Errorf("recover stale shim for %q: %w", name, err)
	case terminalBeforeCleanup:
		// Already terminal: the socket must not outlive a committed status.
		logCleanup(m.cfg.Log, "remove shim.sock after terminal status", os.Remove(l.ShimSock()), "agent", name, "id", id)
	}
	if committed {
		m.iterationFinished(name, id)
	}
	m.runtimes.markStaleKill(name, id, rt)
	m.cfg.Log.Warn("kill recovered unreachable shim", "agent", name, "id", id, "err", rpcErr)
	return nil
}

func (m *Manager) Exec(name, prompt string) (string, error) {
	release, err := m.runtimes.lockLaunch(m.runtimes.baseContext(), name)
	if err != nil {
		return "", err
	}
	defer release()
	return m.execLocked(name, prompt)
}

func (m *Manager) execLocked(name, prompt string) (string, error) {
	rt, err := m.runtimes.forStart(name)
	if err != nil {
		return "", err
	}
	if rt == nil {
		ag, err := m.cfg.Store.Get(name)
		if err != nil {
			return "", err
		}
		if err := m.start(ag); err != nil {
			return "", err
		}
		rt = m.runtimes.runtime(name)
		if rt == nil {
			return "", fmt.Errorf("agent %q is not running after start", name)
		}
	}
	rt.engine.Trigger(prompt)
	return "queued", nil
}

// Remove tears an agent down in mode (see store.RemoveMode). force only
// bypasses the running-guard. Every check runs before the agent stops, so a
// rejected remove leaves the agent as it was.
//
//   - RemoveModeRemove (agent rm): deletes the agents row and its settings,
//     and keeps the history (iterations with tags, ai_requests, CONTEXT.md,
//     audit.jsonl, iterations/); only image/bin/workdir go from the tree.
//   - RemoveModeKeep (compose down): keeps the row stopped with all its data
//     and drops only image/bin/workdir, so a later Reprovision re-unpacks a
//     (possibly new) image in place over the retained history.
//   - RemoveModePurge: deletes every registry row and the whole tree. With no
//     agents row it still purges what a RemoveModeRemove kept.
func (m *Manager) Remove(name string, force bool, mode store.RemoveMode) error {
	if mode != store.RemoveModeRemove && mode != store.RemoveModeKeep && mode != store.RemoveModePurge {
		return fmt.Errorf("unknown remove mode %q", mode)
	}
	ctx := m.runtimes.baseContext()
	begin := m.cfg.BeginRemoval
	if m.cfg.References != nil {
		begin = m.cfg.References.BeginRemoval
	}
	if begin != nil {
		finish, err := begin(ctx, name)
		if err != nil {
			return err
		}
		// The runtime gate opens before shutdown. Keep this marker until the
		// database and filesystem work is complete, including for keep.
		defer finish()
	}
	release, err := m.runtimes.lockAgent(ctx, name)
	if err != nil {
		return err
	}
	ag, err := m.cfg.Store.Get(name)
	if err != nil {
		defer release()
		if mode == store.RemoveModePurge && errors.Is(err, agent.ErrNotFound) {
			return m.purgeLeftovers(name, err)
		}
		return err
	}
	if mode != store.RemoveModeKeep {
		if err := m.checkRemoval(ctx, name, mode); err != nil {
			release()
			return err
		}
	}
	servers, err := m.runtimes.remove(name, ag.Enabled, force)
	// Released before the graceful shutdown: an in-flight tools call of this
	// agent may itself wait for the gate (loop start/stop).
	release()
	if err != nil {
		return err
	}
	shutdownAgentAPIs(m.logger(), servers)

	l := agentdir.New(m.cfg.AgentsDir, name)
	rl := l.WithRuntime(m.cfg.RuntimeDir)
	// Runtime sockets are pure runtime, never data — drop them in every mode.
	logCleanup(m.cfg.Log, "remove agent socket", os.Remove(rl.Sock()), "agent", name)
	logCleanup(m.cfg.Log, "remove shim socket", os.Remove(rl.ShimSock()), "agent", name)

	switch mode {
	case store.RemoveModeKeep:
		if err := m.cfg.Store.DisableKept(ag); err != nil {
			return err
		}
	case store.RemoveModeRemove:
		if err := m.cfg.Store.Remove(name); err != nil {
			return err
		}
	default:
		return m.purgeAgent(name, l)
	}
	for _, d := range []string{l.ImageDir(), l.BinDir(), l.Workdir()} {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	return nil
}

// Ask providers first so a refusal can explain how to clear the reference.
// The durable check also covers owners with no running provider.
func (m *Manager) checkRemoval(ctx context.Context, name string, mode store.RemoveMode) error {
	if m.cfg.RemoveCheck != nil {
		resp, err := m.cfg.RemoveCheck(ctx, name, string(mode))
		if err != nil {
			return err
		}
		if !resp.Allow {
			if resp.Message != "" {
				return errors.New(resp.Message)
			}
			return fmt.Errorf("removal of agent %s refused", name)
		}
	}
	if m.cfg.References != nil {
		return m.cfg.References.CheckRemoval(ctx, name)
	}
	return nil
}

// purgeAgent hard-deletes the core rows (iterations/secrets/agents), the
// agent-keyed side-table rows, and the whole durable tree.
func (m *Manager) purgeAgent(name string, l agentdir.Layout) error {
	if err := m.cfg.Store.Delete(name); err != nil && !errors.Is(err, agent.ErrNotFound) {
		return err
	}
	if err := m.cfg.Store.PurgeAgentData(name); err != nil {
		return err
	}
	return os.RemoveAll(l.Root)
}

// purgeLeftovers purges what a RemoveModeRemove kept of an agent whose row is
// gone. With nothing left it returns notFound.
func (m *Manager) purgeLeftovers(name string, notFound error) error {
	// No row vouches for the name, and it becomes a path to delete.
	if !agent.ValidName(name) {
		return notFound
	}
	l := agentdir.New(m.cfg.AgentsDir, name)
	rows, err := m.cfg.Store.HasAgentRows(name)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(l.Root); !rows && os.IsNotExist(statErr) {
		return notFound
	}
	return m.purgeAgent(name, l)
}

// Reprovision re-unpacks image into an existing agent's rebuildable tree
// (image/bin/workdir) and restarts its loop, WITHOUT touching CONTEXT.md,
// iterations or audit.jsonl. It is the up-side counterpart of a preserving
// Remove: after a data-preserving down, up calls this to bring the agent back on
// the (possibly new) image while keeping its history. When imageRef differs from
// the stored one this performs an in-place image swap (the row's image_ref/digest
// are updated to the new image). An empty imageRef keeps the agent's current
// image.
func (m *Manager) Reprovision(name, imageRef string) error {
	release, err := m.runtimes.lockLaunch(m.runtimes.baseContext(), name)
	if err != nil {
		return err
	}
	defer release()
	// Check before swapping files or saving settings. The gate keeps a new
	// restore from reserving this name until the swap and start are complete.
	if _, err := m.runtimes.forStart(name); err != nil && !errors.Is(err, errIterationAdopting) {
		return err
	}
	// The store lock, not a name lock: the swap replaces the agent's image
	// tree, which pending activation of the same agent also writes, and it
	// can move the agent between image names.
	return m.cfg.ImgStore.WithStoreLock(func() error { return m.reprovision(name, imageRef) })
}

func (m *Manager) reprovision(name, imageRef string) error {
	ag, err := m.cfg.Store.Get(name)
	if err != nil {
		return err
	}
	candidate, ref, man, err := m.reprovisionCandidate(ag, imageRef)
	if err != nil {
		return err
	}
	if err := m.installReprovisionedImage(ag, candidate, ref, man); err != nil {
		return err
	}
	m.agentChanged(name, modproto.ChangedImage)
	return m.start(candidate)
}

func (m *Manager) imageCapabilityResolver() modulecaps.ExternalResolver {
	if m.cfg.ExternalCapabilities != nil {
		return m.cfg.ExternalCapabilities
	}
	return modulehost.ResolveInstalledMetadata(filepath.Join(filepath.Dir(m.cfg.ImgStore.Dir), "modules"))
}

func (m *Manager) Screen(name string) (string, error) {
	client, _, err := m.currentShimClient(name)
	if err != nil {
		return "", err
	}
	return client.Screen()
}

func (m *Manager) SendKeys(name, keys string) error {
	client, _, err := m.currentShimClient(name)
	if err != nil {
		return err
	}
	return client.SendKeys(keys)
}

func (m *Manager) SendKeysItems(name string, items []shim.KeyItem) error {
	client, _, err := m.currentShimClient(name)
	if err != nil {
		return err
	}
	return client.SendKeysItems(items)
}

func (m *Manager) Attach(name string, cols, rows int) (net.Conn, error) {
	client, _, err := m.currentShimClient(name)
	if err != nil {
		if errors.Is(err, errNoIteration) {
			return nil, fmt.Errorf("%w: %w", dispatch.ErrNoTerminalSession, err)
		}
		return nil, err
	}
	conn, err := client.Attach(cols, rows)
	var rpcErr *shim.RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == -32601 {
		return nil, fmt.Errorf("%w: %w", dispatch.ErrNoTerminalSession, err)
	}
	return conn, err
}

func (m *Manager) Resize(name string, cols, rows int) error {
	client, _, err := m.currentShimClient(name)
	if err != nil {
		return err
	}
	return client.Resize(cols, rows)
}

// currentShimClient resolves the current iteration and connects to its shim
// while holding the agent's handoff lock for reading. Adoption cleanup takes
// that lock for writing before it releases startAfter, so a stable per-agent
// socket path cannot be rebound to a replacement iteration between resolution
// and connection.
func (m *Manager) currentShimClient(name string) (*shim.Client, iterationTarget, error) {
	// The engine can finish while we dial. Keep a forced restore from
	// replacing the target until the connection is bound to the old shim.
	release, restoring := m.runtimes.tryUse(name)
	if restoring != nil {
		return nil, iterationTarget{}, fmt.Errorf("agent %q is being restored", name)
	}
	defer release()
	handoff := &m.runtimes.locksFor(name).handoff
	handoff.RLock()
	defer handoff.RUnlock()
	sock := agentdir.New(m.cfg.AgentsDir, name).WithRuntime(m.cfg.RuntimeDir).ShimSock()
	target, err := m.runtimes.currentTarget(name, sock)
	if err != nil {
		return nil, iterationTarget{}, err
	}
	client, err := m.cfg.ConnectShim(target.sock)
	if err != nil {
		return nil, target, err
	}
	return client, target, nil
}

// LiveState derives an agent's reported lifecycle state from reality — never
// from a persisted column. The master !enabled switch wins over everything
// else, reporting "stopped" regardless of a stale error_reason; then error_reason wins; then an actually-executing
// iteration (a live engine with a current id, or a live iteration on disk
// during the post-crash adopt window) reports "running" unless its AI-proxy
// activity is stale; otherwise an
// enabled agent with nothing live is "idle".
func (m *Manager) LiveState(name string) (string, error) {
	a, err := m.cfg.Store.Get(name)
	if err != nil {
		return "", err
	}
	return m.LiveStateOf(a), nil
}

// LiveStateOf is LiveState for an agent row the caller has already read.
func (m *Manager) LiveStateOf(a agent.Agent) string {
	return m.LiveStatusOf(a).State
}

// liveStateWithoutProbe is the live state before the stall probe. stalled is
// the iteration whose AI-proxy activity is older than the stall timeout; its
// state is "error" until the probe finds a live agent command.
func (m *Manager) liveStateWithoutProbe(a agent.Agent) (state, stalled string) {
	name := a.Name
	// Master switch wins: a disabled agent is "stopped" regardless of a stale
	// error_reason.
	if !a.Enabled {
		return "stopped", ""
	}
	if a.ErrorReason != "" {
		return "error", ""
	}
	if iterationID := m.runtimes.currentIterationID(name); iterationID != "" {
		it, err := m.cfg.Store.GetIteration(name, iterationID)
		if err == nil {
			last := it.StartedAt
			if it.LastAIRequestAt != "" {
				last = it.LastAIRequestAt
			}
			if at, err := store.ParseTime(last); err == nil &&
				m.cfg.Clock().Sub(at) >= time.Duration(a.AIStallTimeoutS)*time.Second {
				return "error", iterationID
			}
		}
		return "running", ""
	}
	if m.hasLiveIterationOnDisk(name) {
		return "running", ""
	}
	// Enabled but nothing executing (loop on-waiting or loop off) → idle.
	return "idle", ""
}

// hasLiveIterationOnDisk reports whether a shim socket exists for the agent's
// current iteration — the signal that an iteration is mid-flight during the
// reattach/adopt window before the engine is registered in runs.
func (m *Manager) hasLiveIterationOnDisk(name string) bool {
	sock := agentdir.New(m.cfg.AgentsDir, name).WithRuntime(m.cfg.RuntimeDir).ShimSock()
	_, err := os.Stat(sock)
	return err == nil
}

// ActiveAgents is the number of running per-agent loop engines — the
// active-agents gauge for telemetry (spec §14).
func (m *Manager) ActiveAgents() int {
	return m.runtimes.count()
}

// Shutdown cancels every engine and reattach goroutine and waits for them to
// quiesce (bounded by shutdownWait) so daemon teardown does not race the store
// Close that follows it.
func (m *Manager) Shutdown() {
	shutdownAgentAPIs(m.logger(), m.runtimes.shutdown())

	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(shutdownWait):
		m.cfg.Log.Warn("shutdown: goroutines did not quiesce in time", "timeout", shutdownWait)
	}
}

func shutdownAgentAPIs(log *slog.Logger, servers map[*agentapi.Server]struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	for srv := range servers {
		if srv != nil {
			if err := srv.Shutdown(ctx); err != nil {
				log.Warn("shutdown agent API server", "err", err)
			}
		}
	}
}

func (m *Manager) callerGroup(caller groupproto.Member) (groupproto.Group, error) {
	s, err := m.cfg.GroupServices.Snapshot(m.runtimes.baseContext())
	if err != nil {
		return groupproto.Group{}, err
	}
	group := groups.Membership(s, caller.Name, caller.Incarnation)
	if group.Name == "" {
		return group, groupError("agent %q is not assigned to a group", caller.Name)
	}
	_, err = m.currentMember(caller)
	return group, err
}

func (m *Manager) currentMember(member groupproto.Member) (agent.Agent, error) {
	a, err := m.cfg.Store.Get(member.Name)
	if err != nil {
		return agent.Agent{}, err
	}
	if member.Incarnation == "" || a.ModuleView().Incarnation != member.Incarnation {
		return agent.Agent{}, store.ErrAgentChanged
	}
	return a, nil
}

func (m *Manager) groupMember(caller groupproto.Member, name string) (groupproto.Member, error) {
	group, err := m.callerGroup(caller)
	if err != nil {
		return groupproto.Member{}, err
	}
	for _, member := range group.Members {
		if member.Name == name && member.Incarnation != "" {
			return member, nil
		}
	}
	return groupproto.Member{}, groupError("agent %q is not in your group", name)
}

// groupError is a group tools request the calling agent must correct.
func groupError(format string, args ...any) error {
	return api.UserError{Code: "group_failed", Msg: fmt.Sprintf(format, args...)}
}

func (m *Manager) groupToolsInfo(caller groupproto.Member) (map[string]any, error) {
	group, err := m.callerGroup(caller)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(group.Members))
	for _, member := range group.Members {
		names = append(names, member.Name)
	}
	return map[string]any{"name": group.Name, "group": group.Name, "agent": caller.Name, "role": roleOf(caller.Name, group.Lead),
		"lead": group.Lead, "broadcast": "group:" + group.Name, "shared_dir": group.SharedDir, "members": names}, nil
}

func (m *Manager) groupToolsStatus(caller groupproto.Member, member string) (map[string]any, error) {
	group, err := m.callerGroup(caller)
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(group.Members))
	for _, id := range group.Members {
		if member != "" && member != id.Name {
			continue
		}
		a, err := m.currentMember(id)
		if err != nil {
			return nil, err
		}
		if member != "" {
			return map[string]any{"member": m.groupStatusRow(a, group.Lead)}, nil
		}
		rows = append(rows, m.groupStatusRow(a, group.Lead))
	}
	if member != "" {
		return nil, groupError("agent %q is not in your group", member)
	}
	return map[string]any{"members": rows, "count": len(rows)}, nil
}

func (m *Manager) groupStatusRow(a agent.Agent, lead string) map[string]any {
	state := m.LiveStateOf(a)
	row := map[string]any{
		"name": a.Name, "role": roleOf(a.Name, lead), "state": state,
		"enabled": a.Enabled, "status_message": a.StatusMessage,
		"status_updated": a.StatusUpdated,
	}
	if m.runtimes.runtime(a.Name) != nil {
		row["current_iteration"] = m.runtimes.engineIterationID(a.Name)
	}
	return row
}

func roleOf(agentName, lead string) string {
	if agentName == lead {
		return "lead"
	}
	return "member"
}

func (m *Manager) groupToolsObserve(caller groupproto.Member, member string, tail int) (map[string]any, error) {
	id, err := m.groupMember(caller, member)
	if err != nil {
		return nil, err
	}
	if _, err = m.currentMember(id); err != nil {
		return nil, err
	}
	evs, err := audit.ReadEvents(agentdir.New(m.cfg.AgentsDir, member).AuditLog(), tail, 0)
	if err != nil {
		return nil, err
	}
	if _, err = m.currentMember(id); err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(evs))
	for _, ev := range evs {
		data := "{}"
		if ev.Data != nil {
			if b, err := json.Marshal(ev.Data); err == nil {
				data = string(b)
			}
		}
		rows = append(rows, map[string]any{"seq": ev.Seq, "kind": ev.Type, "source": ev.Source,
			"iteration_id": ev.IterationID, "data": data, "at": ev.TS})
	}
	return map[string]any{"member": member, "events": rows, "count": len(rows), "tail": tail}, nil
}

func (m *Manager) groupToolsLoop(caller groupproto.Member, member, action string) (map[string]any, error) {
	id, err := m.groupMember(caller, member)
	if err != nil {
		return nil, err
	}
	updated, err := m.toolsLoopControl(id, action)
	if err != nil {
		return nil, err
	}
	return map[string]any{"member": member, "action": action,
		"enabled": updated.Enabled}, nil
}

// toolsLoopControl is the agent-facing Start/Stop and returns the stored row.
func (m *Manager) toolsLoopControl(id groupproto.Member, action string) (agent.Agent, error) {
	switch action {
	case "start":
		if err := m.enable(id.Name, modproto.ChangedStart, id.Incarnation); err != nil {
			return agent.Agent{}, err
		}
	case "stop":
		if err := m.stop(id.Name, false, id.Incarnation); err != nil {
			return agent.Agent{}, err
		}
	default:
		return agent.Agent{}, api.UserError{Code: "bad_action", Msg: fmt.Sprintf("unknown loop action %q", action)}
	}
	return m.currentMember(id)
}

// BuildAgentImage is the synchronous builder for the Stores agent tool.
// Recheck the agent under the image lock, which also excludes image activation.
func (m *Manager) BuildAgentImage(ctx context.Context, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	var zero modproto.AgentImageBuildResult
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	// Migration takes the store lock, so it must run before the name lock.
	if err := m.cfg.ImgStore.MigrateOnce(); err != nil {
		return zero, err
	}
	unlock, err := m.cfg.ImgStore.LockRef(req.Name)
	if err != nil {
		return zero, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	ag, err := m.cfg.Store.Get(req.Agent)
	if errors.Is(err, agent.ErrNotFound) {
		return zero, api.UserError{Status: http.StatusNotFound, Code: modproto.CodeAgentNotFound, Msg: "agent not found"}
	}
	if err != nil {
		return zero, err
	}
	if !slices.Contains(ag.Capabilities, "image-creator") {
		return zero, agentapi.CapabilityDisabled("image-creator")
	}
	workdir := agentdir.New(m.cfg.AgentsDir, ag.Name).Workdir()
	return m.buildImageForAgentLocked(ctx, workdir, req)
}

func (m *Manager) buildImageForAgentLocked(ctx context.Context, workdir string, req modproto.AgentImageBuildRequest) (modproto.AgentImageBuildResult, error) {
	var assemblyDir string
	sourceError := func(err error) error {
		msg := err.Error()
		if assemblyDir != "" {
			// A missing inherited skill or prompt belongs to the source.
			// Report its relative path without the private assembly directory.
			msg = strings.ReplaceAll(msg, assemblyDir, ".")
		}
		return api.UserError{Code: "build_failed", Msg: msg}
	}
	abs := req.Path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(workdir, abs)
	}
	abs, err := filepath.EvalSymlinks(filepath.Clean(abs))
	if err != nil {
		return modproto.AgentImageBuildResult{}, sourceError(err)
	}
	parsed, err := imagefile.ParseV2(abs)
	if err != nil {
		return modproto.AgentImageBuildResult{}, sourceError(err)
	}
	// An empty tag publishes the declared image_version and latest, exactly as
	// the operator CLI does.
	var requested []string
	if req.Tag != "" {
		requested = []string{req.Tag}
	}
	refs, _, err := image.BuildRefs(req.Name, requested, parsed.ImageVersion)
	if err != nil {
		return modproto.AgentImageBuildResult{}, sourceError(err)
	}
	imgStore := m.cfg.ImgStore
	baseDir := filepath.Dir(imgStore.Dir)
	layout := paths.Paths{Base: baseDir}
	modulesDir := layout.ModulesDir()
	if len(parsed.Extends) > 0 {
		assembled, cleanup, err := imagefile.Assemble(abs, filepath.Join(baseDir, "image-build"), imagefile.ResolveRoots{Modules: modulesDir})
		if err != nil {
			if _, ok := errors.AsType[*imagefile.StagingError](err); ok {
				return modproto.AgentImageBuildResult{}, err
			}
			return modproto.AgentImageBuildResult{}, sourceError(err)
		}
		defer cleanup()
		assemblyDir = assembled
		if parsed, err = imagefile.ParseV2(assembled); err != nil {
			if _, ok := errors.AsType[*os.PathError](err); ok {
				return modproto.AgentImageBuildResult{}, err
			}
			return modproto.AgentImageBuildResult{}, sourceError(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return modproto.AgentImageBuildResult{}, err
	}
	man, err := image.BuildV2(parsed, imagefile.ResolveRoots{Modules: modulesDir}, refs[0], imgStore, time.Now, m.imageCapabilityResolver())
	if err != nil {
		// Version conflicts are public even though the store checks them during
		// publication. Other publication errors can contain private storage paths.
		var source *image.BuildSourceError
		var conflict *image.VersionConflictError
		if errors.As(err, &source) || errors.As(err, &conflict) {
			return modproto.AgentImageBuildResult{}, sourceError(err)
		}
		return modproto.AgentImageBuildResult{}, err
	}
	tags := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref != refs[0] {
			if err := imgStore.SetTag(ref, man.Digest); err != nil {
				return modproto.AgentImageBuildResult{}, err
			}
		}
		tags = append(tags, ref.Tag)
	}
	return modproto.AgentImageBuildResult{
		Name: man.Name, Tag: refs[0].Tag, Tags: tags, Digest: man.Digest, Layers: len(man.Layers),
	}, nil
}

func cwdOf(ag agent.Agent, l agentdir.Layout) string {
	if ag.Cwd != "" {
		return ag.Cwd
	}
	return l.Workdir()
}

func pick(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func mergeEnv(base, over map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range over {
		out[k] = v
	}
	return out
}

// ensure the interface is satisfied at compile time
var _ dispatch.ServiceControl = (*Manager)(nil)
