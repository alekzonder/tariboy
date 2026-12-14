package scripts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
)

// Name is the module name; Exec is its executable.
const (
	Name = "scripts"
	Exec = "tariboy-module-scripts"
)

// capability is the agent capability the agent routes need.
const capability = "scripts"

// dbFile is the module database in the module's workdir.
const dbFile = "scripts.db"

// Config configures the module.
type Config struct {
	// Version is the module version; the manifest also requires a core of at
	// least this version.
	Version string
	// Self is the module executable that runs one script as
	// <Self> __script-run -- argv…; empty means the resolved os.Executable.
	Self string
	// Clock is read for every recorded time; nil means time.Now.
	Clock func() time.Time
	// Log receives the module's log; nil means slog.Default().
	Log *slog.Logger
}

// control is what the commands and agent routes need of the supervisor;
// tests replace it.
type control interface {
	RunOnce(agent string, in CreateOnce) (Definition, Run, error)
	ScheduleScript(agent string, in CreateSchedule) (Definition, Run, error)
	RerunScript(agent, scriptID string) (Run, error)
	ListScripts(agent string) ([]Definition, error)
	ListScriptRuns(agent, scriptID string) ([]Run, error)
	GetScriptRun(agent, runID string) (Run, error)
	LogScriptRun(agent, runID string) (string, error)
	OpenScriptLog(agent, runID string) (io.ReadCloser, string, error)
	CancelScriptTarget(agent, id string) error
	RemoveScript(agent, scriptID string) error
}

// state is what a running module serves with. st and sup are nil in tests
// that serve a fake control.
type state struct {
	core modkit.Core
	ctl  control
	st   *Store
	sup  *Supervisor
}

// Module is the agent scripts module: the modkit description of its surface
// and the start function that brings it up.
type Module struct {
	*modkit.Module
	cfg Config

	// mu guards cur and reason: handlers hold it for reading while they use
	// the state, so Start's shutdown waits for them before it closes the
	// store.
	mu    sync.RWMutex
	cur   *state
	ready chan struct{}
	once  sync.Once
	// reason is the reason of the module.stop hook, empty until it came.
	reason string
}

// setStopReason records the reason of the module.stop hook; the first one
// stands.
func (m *Module) setStopReason(reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reason == "" {
		m.reason = reason
	}
}

func (m *Module) stopReason() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.reason
}

// New returns the module. Its handlers answer 503 until Start has brought the
// store and the supervisor up.
func New(cfg Config) *Module {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	m := &Module{cfg: cfg, ready: make(chan struct{})}
	m.Module = &modkit.Module{
		Name: Name, Version: cfg.Version,
		Manifest: func() modproto.Manifest { return manifest(cfg.Version) },
		Commands: m.commands(),
		Routes:   m.routes,
		Hooks: map[string]modkit.HookFunc{
			modproto.HookAgentExport:  m.hookExport,
			modproto.HookAgentImport:  m.hookImport,
			modproto.HookDataSnapshot: m.hookSnapshot,
			modproto.HookModuleStop:   m.hookStop,
		},
	}
	return m
}

// Manifest returns the protocol 2 manifest of the module at version: the
// content of its plugin.json.
func Manifest(version string) modproto.Manifest {
	return New(Config{Version: version}).FullManifest()
}

// manifest is the part of the manifest the code does not derive: everything
// but the commands and hooks.
func manifest(version string) modproto.Manifest {
	return modproto.Manifest{
		Name: Name, Version: version, Exec: Exec,
		Description:  "Agent scripts: one-shot and fixed-interval local commands run as the agent",
		Requires:     modproto.Requires{Core: ">=" + version, Modules: map[string]string{}},
		Permissions:  []string{modproto.PermMailSend, modproto.PermAgentsRead, modproto.PermAgentsRuntime, modproto.PermEventsRead},
		Capabilities: []string{capability},
		// The module owns the kind of its result letters, so no other module
		// may claim it; the kind carries no reply rule and no prompt hint.
		Mail: modproto.MailV2{Senders: []string{SenderScripts}, LegacyKeyPrefixes: []string{"script-result:"},
			Kinds: []modproto.MailKind{{Kind: KindResult}}},
		API: modproto.API{
			Groups:      []modproto.Group{{Path: "script", Summary: "Manage agent background scripts"}},
			RawRoutes:   []modproto.Route{{Method: http.MethodGet, Path: downloadRoute}},
			AgentRoutes: agentRoutes(),
		},
		AgentBins: []modproto.AgentBin{{Name: "tscripts", Exec: "tariboy-scripts"}},
		Events:    []string{modproto.EventAgentRemoved},
		AgentData: []modproto.AgentData{
			{Name: "scripts", OnRemove: "delete", Backup: true},
			{Name: "script_runs", OnRemove: "delete", Backup: true},
			{Name: "script_result_outbox", OnRemove: "delete", Backup: true},
		},
		LegacyTables: append([]string(nil), legacyTables...),
	}
}

// Ready is closed once Start serves: the store is open, the legacy rows are
// imported and the supervisor runs.
func (m *Module) Ready() <-chan struct{} { return m.ready }

// serve makes the handlers use s and returns the reason of a module.stop
// hook that came before, which then found no state to stop.
func (m *Module) serve(s *state) string {
	m.mu.Lock()
	m.cur = s
	reason := m.reason
	m.mu.Unlock()
	if s != nil {
		m.once.Do(func() { close(m.ready) })
	}
	return reason
}

// errNotReady is the answer of a handler before Start serves or after it
// stopped.
var errNotReady = modkit.Error{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "scripts are not available"}

// with runs f with the current state, holding it for reading; it returns
// errNotReady when the module does not serve.
func (m *Module) with(f func(s *state) (any, error)) (any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.cur == nil {
		return nil, errNotReady
	}
	return f(m.cur)
}

// eventsCursorKey is the meta key of the event cursor.
const eventsCursorKey = "events:cursor"

// Start opens the module database in env.Workdir, takes the legacy rows over,
// catches up on the event log, starts the supervisor, the result publisher
// and the event loop, and serves until ctx ends. Then it stops them and
// closes the store last. An error of the import or of the catch-up ends Start
// before anything is served or run (an unreachable core is waited for first,
// see modkit.WaitForCore): an empty list or a reused id would follow
// from serving without the legacy rows, and a schedule of an agent removed
// while the module was down could fire for a new agent of the same name. A
// module.stop hook that came before the supervisor started makes Start
// return without starting it.
func (m *Module) Start(ctx context.Context, env modkit.Env) error {
	self, err := m.self()
	if err != nil {
		return err
	}
	st, err := OpenStore(filepath.Join(env.Workdir, dbFile), m.cfg.Clock)
	if err != nil {
		return err
	}
	defer st.Close()
	// The daemon starts its modules before its socket listens: the first
	// core calls wait for it, up to modkit's bound.
	if err := modkit.WaitForCore(ctx, func(ctx context.Context) error {
		return st.ImportLegacy(ctx, env.Core, ImportOptions{Log: m.cfg.Log})
	}); err != nil {
		return startError(ctx, err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	pub := NewPublisher(st, env.Core, m.cfg.Clock, m.cfg.Log)
	sup := NewSupervisor(SupervisorConfig{Store: st, Core: env.Core, Self: self, Clock: m.cfg.Clock, Log: m.cfg.Log, OnResult: pub.Wake})
	if err := modkit.WaitForCore(ctx, func(ctx context.Context) error {
		return m.drainEvents(ctx, env.Core, st, sup)
	}); err != nil {
		return startError(ctx, err)
	}
	if m.stopReason() != "" {
		return nil
	}
	if err := sup.Start(runCtx); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		pub.Run(runCtx)
	}()
	events := make(chan error, 1)
	go func() {
		defer wg.Done()
		events <- m.followEvents(runCtx, env.Core, st, sup)
	}()
	if reason := m.serve(&state{core: env.Core, ctl: sup, st: st, sup: sup}); reason != "" {
		// The hook came while the supervisor started and found nothing.
		sup.Stop(reason)
	}
	var result error
	select {
	case <-ctx.Done():
	case result = <-events:
	}
	// No handler uses the store once the state is cleared.
	m.serve(nil)
	cancel()
	// The module.stop hook stopped the supervisor with its reason already, or
	// came before it started; without the hook the runs are left for the
	// next process, as in a handoff.
	sup.Stop(m.stopReason())
	wg.Wait()
	return result
}

// startError is the result of a Start that ended before serving: nil when
// ctx ended (the daemon stopped the module while it waited for the core or
// imported), err otherwise.
func startError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (m *Module) self() (string, error) {
	if m.cfg.Self != "" {
		return m.cfg.Self, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// Error mapping, as internal/core/api/errors.go maps the script sentinels today.
var sentinels = []struct {
	err    error
	status int
	code   string
	msg    string
}{
	{ErrNotFound, http.StatusNotFound, "not_found", "script or run not found"},
	{ErrActive, http.StatusConflict, "script_active", ErrActive.Error()},
	{ErrMode, http.StatusConflict, "script_mode", ErrMode.Error()},
	{ErrConflict, http.StatusConflict, "script_conflict", ErrConflict.Error()},
	{ErrInvalid, http.StatusBadRequest, "invalid_script", ""},
}

// publicError maps a script or core error to the answer the daemon gave for
// it; agent names the agent of the call, for the core's not-found answer. Any
// other error is returned as it is and answered 500 internal.
func publicError(agent string, err error) error {
	var me modkit.Error
	if err == nil || errors.As(err, &me) {
		return err
	}
	for _, s := range sentinels {
		if errors.Is(err, s.err) {
			msg := s.msg
			if msg == "" {
				msg = err.Error()
			}
			return modkit.Error{Status: s.status, Code: s.code, Msg: msg}
		}
	}
	if errors.Is(err, ErrStopping) {
		return modkit.Error{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "scripts are stopping"}
	}
	return coreError(agent, err)
}

// coreError maps an error of a core call: an unknown agent is the answer of
// the daemon's getAgent (400 not_found), an unreachable core is 503.
func coreError(agent string, err error) error {
	if modkit.IsUnreachable(err) {
		return modkit.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Msg: "the core cannot be reached"}
	}
	var ce *modkit.CoreError
	if errors.As(err, &ce) {
		switch {
		case ce.Status == http.StatusNotFound:
			return modkit.Error{Code: "not_found", Msg: "agent " + agent + " not found"}
		case ce.Status == http.StatusServiceUnavailable:
			return modkit.Error{Status: http.StatusServiceUnavailable, Code: "unavailable", Msg: "the core cannot be reached"}
		}
	}
	return err
}

// checkAgent answers what the daemon's getAgent answered for an agent the
// core does not know.
func checkAgent(ctx context.Context, core modkit.Core, agent string) error {
	if _, err := core.Agent(ctx, agent); err != nil {
		return coreError(agent, fmt.Errorf("agent %s: %w", agent, err))
	}
	return nil
}
