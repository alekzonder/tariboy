package scripts

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/scriptproto"
)

const (
	// scriptPollInterval is how often the supervisor scans for due and
	// pending runs and probes the runs it watches.
	scriptPollInterval = 100 * time.Millisecond
	// scriptCancelGrace is how long a cancelled or interrupted run has
	// between TERM and KILL.
	scriptCancelGrace = 2 * time.Second
)

// errScriptLost ends a run whose process is gone without a result, or that a
// plain stop ended: the run is interrupted.
var errScriptLost = errors.New("script process lost")

// ErrStopping is returned by an operation that would change runs after Stop.
var ErrStopping = errors.New("script supervisor is stopping")

// errNoStore is the error of every operation of a supervisor without a store.
var errNoStore = errors.New("script store not configured")

// SupervisorConfig configures a Supervisor.
type SupervisorConfig struct {
	// Store holds the definitions, runs and result outbox.
	Store *Store
	// Core is the daemon's module API: agents and launch environments.
	Core modkit.Core
	// Self is the module executable, run as <Self> __script-run -- argv… to
	// own one run.
	Self string
	// Clock is read for every time the supervisor records or compares; nil
	// means time.Now.
	Clock func() time.Time
	// Log receives the supervisor's log; nil means slog.Default().
	Log *slog.Logger
	// OnResult is called after a run's result row is written; the caller wires
	// it to Publisher.Wake. It may be nil.
	OnResult func()
}

// Supervisor runs agents' durable scripts: it starts claimed runs as their
// agent and records how each ended. Its mutex guards only the process maps
// and the stop state; no Store call, core call or process operation runs
// under it.
type Supervisor struct {
	cfg   SupervisorConfig
	poll  time.Duration
	grace time.Duration

	// wake wakes the supervisor after a new record is created. It is
	// deliberately buffered: callers never wait for a process to start in
	// order to receive a script ID.
	wake chan struct{}

	mu sync.Mutex
	// runs holds a nil placeholder while a run starts.
	runs     map[string]*scriptProc
	cancels  map[string]bool
	stopping bool
	reason   string
	cancel   context.CancelFunc
	done     chan struct{}

	// bg counts the process reapers and kill timers.
	bg sync.WaitGroup

	// beforeLogRootOpen runs between the check of a scripts directory and
	// its open; a test hook, nil in production.
	beforeLogRootOpen func()
}

// scriptProc is one run the supervisor watches: started by this process or
// adopted from the previous one. The run's __script-run wrapper leads the
// process group pid and holds the lock of statePath until it exits.
type scriptProc struct {
	run       Run
	pid       int
	statePath string
	logPath   string
}

// NewSupervisor returns a supervisor; Start begins its work.
func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Supervisor{
		cfg: cfg, poll: scriptPollInterval, grace: scriptCancelGrace,
		wake: make(chan struct{}, 1),
		runs: map[string]*scriptProc{}, cancels: map[string]bool{},
	}
}

func runKey(agent, id string) string { return agent + "/" + id }

func (s *Supervisor) notifyResult() {
	if s.cfg.OnResult != nil {
		s.cfg.OnResult()
	}
}

// Wake makes the supervisor scan for due and pending runs now, for example
// after rows were imported for an agent.
func (s *Supervisor) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Start adopts the runs a previous process left running, ends the runs whose
// process is lost, and starts the supervision loop. It returns once the loop
// runs; Stop ends it. Cancelling ctx without Stop ends the loop like a
// handoff: the runs keep going for the next process to adopt.
func (s *Supervisor) Start(ctx context.Context) error {
	if err := s.checkRunning(); err != nil {
		return err
	}
	adopted, err := s.adoptRunningScripts()
	if err != nil {
		return fmt.Errorf("adopt scripts: %w", err)
	}
	if err := s.cfg.Store.RecoverRunning(func(r Run) bool { return adopted[runKey(r.Agent, r.ID)] }); err != nil {
		return fmt.Errorf("recover scripts: %w", err)
	}
	// The results of the runs lost at the restart go out now, not on the
	// publisher's next tick.
	s.notifyResult()
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		cancel()
		return ErrStopping
	}
	s.cancel, s.done = cancel, done
	s.mu.Unlock()
	go s.loop(loopCtx, done)
	return nil
}

func (s *Supervisor) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.poll)
	defer ticker.Stop()
	for {
		s.superviseScripts(ctx)
		s.watchScripts()
		select {
		case <-ctx.Done():
			// Without Stop (an empty reason) nothing executes rows from now
			// on either, so the changing operations refuse as after Stop.
			s.mu.Lock()
			s.stopping = true
			reason := s.reason
			s.mu.Unlock()
			s.stopScripts(reason)
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

// Stop ends the supervision. With the reason handoff the runs keep going for
// the next process to adopt and nothing is written; any other reason (stop,
// disable) interrupts them as the daemon's plain stop did: TERM to each group,
// KILL after the grace period, status interrupted and a result each. Later
// operations that would change runs return ErrStopping. Stop is idempotent.
func (s *Supervisor) Stop(reason string) {
	s.mu.Lock()
	first := !s.stopping
	if first {
		s.stopping, s.reason = true, reason
	}
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	// A later call, or one after the Start context ended, only waits for the
	// loop; the first reason stands.
	cancel()
	<-done
}

// checkRunning returns the error of an operation that would change runs.
func (s *Supervisor) checkRunning() error {
	if s.cfg.Store == nil {
		return errNoStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return ErrStopping
	}
	return nil
}

func (s *Supervisor) markScriptCancellation(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, tracked := s.runs[key]; !tracked {
		return false
	}
	s.cancels[key] = true
	return true
}

func (s *Supervisor) terminateScriptProcess(key string, pid int) {
	logCleanup(s.cfg.Log, "terminate script process group", syscall.Kill(-pid, syscall.SIGTERM), "run", key, "pid", pid)
	s.afterGrace(func() {
		s.mu.Lock()
		proc := s.runs[key]
		pending := proc != nil && s.cancels[key]
		s.mu.Unlock()
		if !pending {
			return
		}
		// A free lock means the wrapper is gone and its group may belong to
		// someone else by now.
		if alive, _, _ := scriptproto.ProbeState(proc.statePath); alive {
			logCleanup(s.cfg.Log, "kill script process group", syscall.Kill(-pid, syscall.SIGKILL), "run", key, "pid", pid)
		}
	})
}

// afterGrace runs f once the cancel grace has passed.
func (s *Supervisor) afterGrace(f func()) {
	s.bg.Add(1)
	time.AfterFunc(s.grace, func() {
		defer s.bg.Done()
		f()
	})
}

// adoptRunningScripts takes over the runs a previous process left running
// whose wrapper still lives or has recorded a result, and returns their keys.
// Any other running run lost its process. Only the state file decides: a run
// started by tariboy-shim __script-run before the module existed is adopted
// the same way.
func (s *Supervisor) adoptRunningScripts() (map[string]bool, error) {
	runs, err := s.cfg.Store.RunningRuns()
	if err != nil {
		return nil, err
	}
	adopted := map[string]bool{}
	for _, r := range runs {
		if r.PID == nil || r.LogPath == "" {
			continue
		}
		_, logPath, err := scriptLogLocation(r.Agent, r.LogPath)
		if err != nil {
			s.cfg.Log.Warn("script run not adopted", "agent", r.Agent, "run", r.ID, "err", err)
			continue
		}
		statePath := scriptproto.StatePath(logPath)
		alive, state, err := scriptproto.ProbeState(statePath)
		if err != nil {
			s.cfg.Log.Warn("script run not adopted", "agent", r.Agent, "run", r.ID, "err", err)
			continue
		}
		if !alive && state == nil {
			continue
		}
		key := runKey(r.Agent, r.ID)
		s.mu.Lock()
		s.runs[key] = &scriptProc{run: r, pid: *r.PID, statePath: statePath, logPath: logPath}
		if r.CancelRequested {
			s.cancels[key] = true
		}
		s.mu.Unlock()
		if r.CancelRequested && alive {
			s.terminateScriptProcess(key, *r.PID)
		}
		adopted[key] = true
	}
	return adopted, nil
}

// watched returns a copy of the runs with a process.
func (s *Supervisor) watched() map[string]*scriptProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	procs := make(map[string]*scriptProc, len(s.runs))
	for key, proc := range s.runs {
		if proc != nil {
			procs[key] = proc
		}
	}
	return procs
}

// watchScripts finishes every watched run whose wrapper has exited.
func (s *Supervisor) watchScripts() {
	for key, proc := range s.watched() {
		alive, state, err := scriptproto.ProbeState(proc.statePath)
		if err != nil {
			s.cfg.Log.Error("probe script run", "run", key, "err", err)
		}
		if alive {
			continue
		}
		code, runErr := scriptOutcome(state)
		s.finishScript(key, proc.run, code, runErr, proc.logPath)
	}
}

// scriptOutcome maps a wrapper's recorded state to the exit code and error
// finishScript records.
func scriptOutcome(state *scriptproto.ScriptState) (int, error) {
	switch {
	case state == nil:
		return -1, errScriptLost
	case state.ExitCode != nil:
		return *state.ExitCode, nil
	case state.Signal != nil:
		return -1, fmt.Errorf("script ended by signal %d", *state.Signal)
	default:
		return -1, fmt.Errorf("start script: %s", state.StartError)
	}
}

// stopScripts ends the supervisor's watch. In a handoff, or when the loop's
// context ended without Stop, the runs keep going for the next process to
// adopt. A plain stop or a disable interrupts them, as the daemon's plain
// stop always did: TERM to each group, KILL after the grace period.
func (s *Supervisor) stopScripts(reason string) {
	if reason == "" || reason == modproto.StopReasonHandoff {
		// Forgetting the runs keeps a pending cancel timer of this process
		// from signalling a run the next process now owns.
		s.mu.Lock()
		s.runs, s.cancels = map[string]*scriptProc{}, map[string]bool{}
		s.mu.Unlock()
		return
	}
	s.watchScripts()
	procs := s.watched()
	for key, proc := range procs {
		logCleanup(s.cfg.Log, "terminate script process group", syscall.Kill(-proc.pid, syscall.SIGTERM), "run", key, "pid", proc.pid)
	}
	// The grace is counted in poll intervals, not read from a clock, so a
	// test clock that stands still cannot hold the stop.
	tries := int(s.grace / s.poll)
	for key, proc := range procs {
		for {
			if alive, _, _ := scriptproto.ProbeState(proc.statePath); !alive {
				break
			}
			if tries <= 0 {
				logCleanup(s.cfg.Log, "kill script process group", syscall.Kill(-proc.pid, syscall.SIGKILL), "run", key, "pid", proc.pid)
				break
			}
			tries--
			time.Sleep(s.poll)
		}
		s.finishScript(key, proc.run, -1, errScriptLost, proc.logPath)
	}
}

func (s *Supervisor) superviseScripts(ctx context.Context) {
	now := modkit.FormatTime(s.cfg.Clock())
	due, err := s.cfg.Store.DueDefinitions(now)
	if err != nil {
		s.cfg.Log.Error("list due scripts", "err", err)
		return
	}
	for _, definition := range due {
		if _, err := s.cfg.Store.ScheduleNext(definition.Agent, definition.ID); err != nil && !errors.Is(err, ErrConflict) {
			s.cfg.Log.Error("schedule next script run", "agent", definition.Agent, "script", definition.ID, "err", err)
		}
	}
	pending, err := s.cfg.Store.PendingRuns()
	if err != nil {
		s.cfg.Log.Error("list pending script runs", "err", err)
		return
	}
	for _, run := range pending {
		if ctx.Err() != nil {
			return
		}
		s.startScript(ctx, run)
	}
}

// runtimeOutcome is how a start attempt continues after the runtime request.
type runtimeOutcome int

const (
	runtimeOK runtimeOutcome = iota
	// runtimeRetry leaves the run pending for a later tick.
	runtimeRetry
	// runtimeFailed fails the run.
	runtimeFailed
	// runtimeLaunchFailed fails the run with the cause in its log, under the
	// agent directory the core named.
	runtimeLaunchFailed
)

// agentRuntime asks the core how to run command as the agent. An error answer
// of the core about the agent fails the run, as a secrets error did in the
// daemon; launch_failed also names the agent directory, so the cause goes
// into the run's log. The core's own 503 and any other failure (an
// unreachable core, a stopping supervisor) leave the run pending.
func (s *Supervisor) agentRuntime(ctx context.Context, r Run, command string) (modproto.RuntimeResponse, runtimeOutcome, error) {
	rt, err := s.cfg.Core.Runtime(ctx, r.Agent, modproto.RuntimeRequest{Argv: []string{"sh", "-c", command}, ToolsSocket: true})
	if err == nil {
		return rt, runtimeOK, nil
	}
	var ce *modkit.CoreError
	if errors.As(err, &ce) && ce.Status != http.StatusServiceUnavailable {
		// A script that starts without its secrets runs with the wrong
		// environment, so it must not start at all.
		if dir, _ := ce.Details["agent_dir"].(string); ce.Code == modproto.CodeLaunchFailed && dir != "" {
			rt.AgentDir = dir
			return rt, runtimeLaunchFailed, errors.New(ce.Msg)
		}
		return rt, runtimeFailed, fmt.Errorf("load agent runtime: %w", err)
	}
	if !modkit.IsUnreachable(err) && ctx.Err() == nil {
		s.cfg.Log.Warn("script runtime request failed; the run stays pending", "agent", r.Agent, "run", r.ID, "err", err)
	}
	return rt, runtimeRetry, err
}

// startScript claims a pending run and starts it as its agent.
func (s *Supervisor) startScript(ctx context.Context, r Run) {
	key := runKey(r.Agent, r.ID)
	s.mu.Lock()
	if _, running := s.runs[key]; running {
		s.mu.Unlock()
		return
	}
	// A placeholder makes concurrent scan passes unable to start this record
	// twice before its shell has a PID.
	s.runs[key] = nil
	s.mu.Unlock()
	definition, err := s.cfg.Store.GetDefinition(r.Agent, r.ScriptID)
	if err != nil {
		s.finishScript(key, r, -1, fmt.Errorf("load script definition: %w", err), "")
		return
	}
	rt, outcome, err := s.agentRuntime(ctx, r, definition.Command)
	switch outcome {
	case runtimeRetry:
		s.forget(key)
		return
	case runtimeFailed:
		s.failStart(key, r, err)
		return
	case runtimeLaunchFailed:
		s.failLaunch(key, r, rt.AgentDir, err)
		return
	}
	if rt.AgentDir == "" || len(rt.Argv) == 0 {
		s.failStart(key, r, errors.New("load agent runtime: the core gave no agent directory or command"))
		return
	}
	logPath, err := filepath.Abs(filepath.Join(rt.AgentDir, "scripts", r.ID+".log"))
	if err != nil {
		s.finishScript(key, r, -1, fmt.Errorf("resolve script log path: %w", err), "")
		return
	}
	startedAt := s.cfg.Clock()
	claimed, err := s.cfg.Store.ClaimRun(r.Agent, r.ID, modkit.FormatTime(startedAt), logPath)
	if err != nil {
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	if !claimed {
		s.forget(key)
		return
	}
	// The protocol variables go last: os/exec keeps the final value of a
	// duplicated key, so an agent's own environment cannot redefine the protocol.
	env := append(rt.Env, scriptproto.ProtocolEnv()...)
	s.launch(key, r, launchSpec{env: env, argv: rt.Argv, dir: rt.Cwd, logPath: logPath, startedAt: startedAt})
}

// failStart claims a run the core gave no runtime for and fails it. The
// module knows no agent directory without the runtime, so the run has no log.
func (s *Supervisor) failStart(key string, r Run, cause error) {
	claimed, err := s.cfg.Store.ClaimRun(r.Agent, r.ID, modkit.FormatTime(s.cfg.Clock()), "")
	if err != nil {
		s.finishScript(key, r, -1, err, "")
		return
	}
	if !claimed {
		s.forget(key)
		return
	}
	s.finishScript(key, r, -1, cause, "")
}

// failLaunch claims a run whose launch the core could not build, writes the
// cause into its log under agentDir and fails it, as the daemon did when the
// secrets of the agent could not be loaded.
func (s *Supervisor) failLaunch(key string, r Run, agentDir string, cause error) {
	logPath, err := filepath.Abs(filepath.Join(agentDir, "scripts", r.ID+".log"))
	if err != nil {
		s.failStart(key, r, cause)
		return
	}
	claimed, err := s.cfg.Store.ClaimRun(r.Agent, r.ID, modkit.FormatTime(s.cfg.Clock()), logPath)
	if err != nil {
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	if !claimed {
		s.forget(key)
		return
	}
	writeScriptStartFailure(s.cfg.Log, logPath, cause)
	s.finishScript(key, r, -1, cause, logPath)
}

// writeScriptStartFailure puts a start failure into the run's log file, so the
// operator who opens the log of a run that never started sees why. The file is
// created exclusively, like the real log, and a failure to write it is logged.
func writeScriptStartFailure(log *slog.Logger, logPath string, cause error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		logCleanup(log, "create script log directory", err, "path", logPath)
		return
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		logCleanup(log, "create script log", err, "path", logPath)
		return
	}
	_, werr := fmt.Fprintf(f, "error: %v\n", cause)
	logCleanup(log, "write script log", errors.Join(werr, f.Close()), "path", logPath)
}

func (s *Supervisor) forget(key string) {
	s.mu.Lock()
	delete(s.runs, key)
	s.mu.Unlock()
}

// launchSpec is how one claimed run starts.
type launchSpec struct {
	env       []string
	argv      []string
	dir       string
	logPath   string
	startedAt time.Time
}

// launch opens the run's log and state file and starts the __script-run
// wrapper that owns the run.
func (s *Supervisor) launch(key string, r Run, spec launchSpec) {
	logPath := spec.logPath
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	// The wrapper holds the log and the state file from here on; this module
	// keeps no copy, so the run outlives it.
	defer func() { logCleanup(s.cfg.Log, "close script log", logFile.Close(), "agent", r.Agent, "run", r.ID) }()
	if _, err := fmt.Fprintf(logFile, "cwd: %s\n", spec.dir); err != nil {
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	statePath := scriptproto.StatePath(logPath)
	state, err := scriptproto.CreateState(statePath)
	if err != nil {
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	// The run is started through the __script-run wrapper, which records the
	// exit code for whichever process watches the run when it ends.
	cmd := exec.Command(s.cfg.Self, append([]string{scriptproto.ScriptRunMode, "--"}, spec.argv...)...)
	cmd.Dir, cmd.Env = spec.dir, spec.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.ExtraFiles = []*os.File{state}
	err = cmd.Start()
	logCleanup(s.cfg.Log, "close script state", state.Close(), "agent", r.Agent, "run", r.ID)
	if err != nil {
		_, werr := fmt.Fprintf(logFile, "error: %v\n", err)
		logCleanup(s.cfg.Log, "write script log", werr, "agent", r.Agent, "run", r.ID)
		s.finishScript(key, r, -1, err, logPath)
		return
	}
	pid := cmd.Process.Pid
	// Only reaps the process: the state file, not Wait, decides how the run
	// ended, so a process that adopted the run decides the same way.
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		_ = cmd.Wait() // the exit status is the wrapper's, not the script's
		s.Wake()
	}()
	s.recordStart(key, r, pid, statePath, spec)
}

// recordStart stores the pid of a started run and watches it.
func (s *Supervisor) recordStart(key string, r Run, pid int, statePath string, spec launchSpec) {
	pidSet, err := s.cfg.Store.SetRunPID(r.Agent, r.ID, pid)
	if err != nil || !pidSet {
		logCleanup(s.cfg.Log, "terminate script process group", syscall.Kill(-pid, syscall.SIGTERM), "agent", r.Agent, "run", r.ID, "pid", pid)
		if err == nil {
			err = errors.New("script claim was canceled before process startup completed")
		}
		s.finishScript(key, r, -1, err, spec.logPath)
		return
	}
	r.PID, r.StartedAt, r.LogPath = &pid, modkit.FormatTime(spec.startedAt), spec.logPath
	s.mu.Lock()
	s.runs[key] = &scriptProc{run: r, pid: pid, statePath: statePath, logPath: spec.logPath}
	cancelRequested := s.cancels[key]
	s.mu.Unlock()
	if cancelRequested {
		s.terminateScriptProcess(key, pid)
	}
}

func (s *Supervisor) finishScript(key string, r Run, code int, runErr error, logPath string) {
	s.mu.Lock()
	cancelRequested := s.cancels[key]
	delete(s.runs, key)
	delete(s.cancels, key)
	s.mu.Unlock()
	current, err := s.cfg.Store.GetRun(r.Agent, r.ID)
	if err != nil {
		return
	}
	if cancelRequested || current.CancelRequested {
		if err := s.cfg.Store.CancelRun(r.Agent, r.ID, modkit.FormatTime(s.cfg.Clock())); err != nil && !errors.Is(err, ErrConflict) {
			s.cfg.Log.Error("cancel script run", "agent", r.Agent, "run", r.ID, "err", err)
			return
		}
		s.notifyResult()
		return
	}
	// Cancellation wins over a late Wait result, so a killed recurring script
	// cannot resurrect itself as waiting.
	if current.Status == RunCancelled {
		return
	}
	if runErr != nil && code == -1 {
		s.cfg.Log.Error("script start/wait", "agent", r.Agent, "script", r.ID, "err", runErr)
	}
	status := RunFailed
	var exitCode *int
	if errors.Is(runErr, context.Canceled) || errors.Is(runErr, errScriptLost) {
		status = RunInterrupted
	} else if code >= 0 {
		exitCode = &code
		if code == 0 {
			status = RunSucceeded
		}
	}
	if _, err := s.cfg.Store.CompleteRun(r.Agent, r.ID, Completion{Status: status, ExitCode: exitCode, FinishedAt: modkit.FormatTime(s.cfg.Clock()), LogPath: logPath}); err != nil {
		if !errors.Is(err, ErrConflict) {
			s.cfg.Log.Error("complete script run", "agent", r.Agent, "run", r.ID, "err", err)
		}
		return
	}
	s.notifyResult()
}

// RerunScript queues an immediate attempt for an eligible stored definition.
func (s *Supervisor) RerunScript(agentName, scriptID string) (Run, error) {
	if err := s.checkRunning(); err != nil {
		return Run{}, err
	}
	run, err := s.cfg.Store.Rerun(agentName, scriptID)
	if err == nil {
		s.Wake()
	}
	return run, err
}

// checkAgent returns the core's error when agentName is not an agent.
func (s *Supervisor) checkAgent(agentName string) error {
	_, err := s.cfg.Core.Agent(context.Background(), agentName)
	return err
}

// RunOnce creates one local command definition and one immediate asynchronous run.
func (s *Supervisor) RunOnce(agentName string, in CreateOnce) (Definition, Run, error) {
	if err := s.checkRunning(); err != nil {
		return Definition{}, Run{}, err
	}
	if err := s.checkAgent(agentName); err != nil {
		return Definition{}, Run{}, err
	}
	definition, run, err := s.cfg.Store.CreateOnce(agentName, in)
	if err == nil {
		s.Wake()
	}
	return definition, run, err
}

// ScheduleScript creates a fixed-delay recurring local command and its first
// immediate run. Later runs are queued only after the previous run finishes.
func (s *Supervisor) ScheduleScript(agentName string, in CreateSchedule) (Definition, Run, error) {
	if err := s.checkRunning(); err != nil {
		return Definition{}, Run{}, err
	}
	if err := s.checkAgent(agentName); err != nil {
		return Definition{}, Run{}, err
	}
	definition, run, err := s.cfg.Store.CreateSchedule(agentName, in)
	if err == nil {
		s.Wake()
	}
	return definition, run, err
}

// ListScripts lists the agent's definitions, newest first.
func (s *Supervisor) ListScripts(agentName string) ([]Definition, error) {
	if s.cfg.Store == nil {
		return nil, errNoStore
	}
	return s.cfg.Store.ListDefinitions(agentName)
}

// ListScriptRuns lists the runs of one of the agent's definitions, newest first.
func (s *Supervisor) ListScriptRuns(agentName, scriptID string) ([]Run, error) {
	if s.cfg.Store == nil {
		return nil, errNoStore
	}
	return s.cfg.Store.ListRuns(agentName, scriptID)
}

// GetScriptRun returns one of the agent's runs.
func (s *Supervisor) GetScriptRun(agentName, runID string) (Run, error) {
	if s.cfg.Store == nil {
		return Run{}, errNoStore
	}
	return s.cfg.Store.GetRun(agentName, runID)
}

// terminateRun signals the group of a running run whose cancellation is
// recorded: through the cancel timer when the run is watched, once otherwise.
func (s *Supervisor) terminateRun(agentName string, run Run) {
	key := runKey(run.Agent, run.ID)
	tracked := s.markScriptCancellation(key)
	if run.PID == nil {
		return
	}
	if tracked {
		s.terminateScriptProcess(key, *run.PID)
		return
	}
	logCleanup(s.cfg.Log, "terminate untracked script process group", syscall.Kill(-*run.PID, syscall.SIGTERM), "agent", agentName, "run", run.ID, "pid", *run.PID)
}

// CancelScriptTarget records cancellation intent for a running attempt before
// terminating its process group. The run remains active until the wrapper
// exits, preserving the per-definition no-overlap invariant. id is a run or a
// definition.
func (s *Supervisor) CancelScriptTarget(agentName, id string) error {
	if err := s.checkRunning(); err != nil {
		return err
	}
	at := modkit.FormatTime(s.cfg.Clock())
	if run, err := s.cfg.Store.GetRun(agentName, id); err == nil {
		if run.Status == RunRunning {
			run, err = s.cfg.Store.RequestRunCancellation(agentName, id)
			if err != nil {
				return err
			}
			s.terminateRun(agentName, run)
			return nil
		}
		if err := s.cfg.Store.CancelRun(agentName, id, at); err != nil {
			return err
		}
		s.notifyResult()
		return nil
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}

	definition, err := s.cfg.Store.GetDefinition(agentName, id)
	if err != nil {
		return err
	}
	var running *Run
	if definition.LatestRun != nil && definition.LatestRun.Status == RunRunning {
		running = definition.LatestRun
	}
	if err := s.cfg.Store.CancelDefinition(agentName, id, at); err != nil {
		return err
	}
	if running != nil {
		s.terminateRun(agentName, *running)
	}
	s.notifyResult()
	return nil
}

// CancelAgentRuns cancels every active definition and run of agentName
// created at or before upTo (all of them for a zero upTo), as the removal of
// the agent needs: pending runs end cancelled with a result, running ones get
// TERM now and KILL after the grace, and the supervisor stops watching them,
// so it records nothing for them later. Rows created after upTo belong to a
// new agent of the same name and are left alone.
func (s *Supervisor) CancelAgentRuns(agentName string, upTo time.Time) error {
	if err := s.checkRunning(); err != nil {
		return err
	}
	cutoff := ""
	if !upTo.IsZero() {
		cutoff = modkit.FormatTime(upTo)
	}
	inScope := func(createdAt string) bool { return cutoff == "" || createdAt <= cutoff }
	definitions, err := s.cfg.Store.ListDefinitions(agentName)
	if err != nil {
		return err
	}
	at := modkit.FormatTime(s.cfg.Clock())
	for _, definition := range definitions {
		if definition.State != StateActive || !inScope(definition.CreatedAt) {
			continue
		}
		if err := s.cfg.Store.CancelDefinition(agentName, definition.ID, at); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	running, err := s.cfg.Store.RunningRuns()
	if err != nil {
		return err
	}
	for _, run := range running {
		if run.Agent == agentName && inScope(run.CreatedAt) {
			s.forgetAndKill(run)
		}
	}
	s.notifyResult()
	return nil
}

// forgetAndKill stops watching a running run and ends its process group. A
// run still starting keeps its placeholder with a cancellation mark, so the
// start terminates it.
func (s *Supervisor) forgetAndKill(run Run) {
	key := runKey(run.Agent, run.ID)
	s.mu.Lock()
	proc, tracked := s.runs[key]
	if tracked && proc == nil {
		s.cancels[key] = true
		s.mu.Unlock()
		return
	}
	delete(s.runs, key)
	delete(s.cancels, key)
	s.mu.Unlock()
	pid, statePath := 0, ""
	if proc != nil {
		pid, statePath = proc.pid, proc.statePath
	} else if run.PID != nil {
		pid = *run.PID
		if _, logPath, err := scriptLogLocation(run.Agent, run.LogPath); err == nil {
			statePath = scriptproto.StatePath(logPath)
		}
	}
	if pid == 0 || statePath == "" {
		return
	}
	// Only a wrapper that still holds its lock owns the group: a free lock
	// means the pid may belong to someone else by now.
	if alive, _, _ := scriptproto.ProbeState(statePath); !alive {
		return
	}
	logCleanup(s.cfg.Log, "terminate script process group", syscall.Kill(-pid, syscall.SIGTERM), "run", key, "pid", pid)
	s.afterGrace(func() {
		if alive, _, _ := scriptproto.ProbeState(statePath); alive {
			logCleanup(s.cfg.Log, "kill script process group", syscall.Kill(-pid, syscall.SIGKILL), "run", key, "pid", pid)
		}
	})
}

// logCleanup logs a failed cleanup step; nil, a missing file, a gone process
// and a closed file log nothing (a copy of the daemon's loop.logCleanup).
func logCleanup(log *slog.Logger, msg string, err error, args ...any) {
	if err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrClosed) {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	log.Warn(msg, append(args, "err", err)...)
}
