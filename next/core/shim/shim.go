package shim

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"
)

const userHZ = 100 // Linux USER_HZ; cpu_ms = ticks * 1000 / userHZ.

const (
	tmuxExitStatusFilename  = "harness.exit-status"
	defaultTmuxHistoryLimit = 10000
	TmuxSupervisorMode      = "__tmux-supervisor"
	// tmuxSupervisorSockEnv carries the shim RPC socket to the pane
	// supervisor, which reports harness exit there. It is set only on the
	// harness window and removed from the harness environment.
	tmuxSupervisorSockEnv = "TARIBOY_SHIM_SUPERVISOR_SOCK"
	// tmuxSupervisorTokenEnv carries the random token of this shim run. The
	// socket path is shared by all iterations of an agent, so a supervisor
	// left over from the previous iteration can reach the next shim; the
	// token lets the shim reject its reports. Like the socket, it is removed
	// from the harness environment.
	tmuxSupervisorTokenEnv = "TARIBOY_SHIM_SUPERVISOR_TOKEN"
	// tmuxSessionPollInterval is the fallback has-session check for a session
	// that ends without a supervisor exit report.
	tmuxSessionPollInterval = 10 * time.Second
	// tmuxExitNotifyTimeout bounds the supervisor's best-effort exit report.
	tmuxExitNotifyTimeout = time.Second
)

// errHarnessNotStarted answers a Kill that arrives after the RPC socket is
// bound but before the harness exists. Nothing was stopped, so the caller
// should retry.
var errHarnessNotStarted = errors.New("harness not started yet")

var (
	errTmuxExitStatusMissing    = errors.New("missing")
	errTmuxExitStatusUnreadable = errors.New("unreadable")
	errTmuxExitStatusInvalid    = errors.New("invalid")
)

// execCommand is the seam for spawning tmux (and the harness) so tests can
// stub it (e.g. replacing `tmux attach-session` with a plain `cat` echo).
// Defaults to exec.Command; production behaviour is unchanged.
var execCommand = exec.Command

var (
	waitTmuxChildExit = waitChildExit
	killTmuxGroup     = syscall.Kill
	reapTmuxChild     = syscall.Wait4
	// tmuxTermWait and tmuxKillWait bound how long RunTmuxSupervisor waits
	// for the harness after SIGTERM and after SIGKILL; tests shorten them.
	tmuxTermWait = 2 * time.Second
	tmuxKillWait = 2 * time.Second
	// tmuxPaneCloseWait bounds how long the shim lets a reported pane close on
	// its own, checking every tmuxPaneClosePoll, before it kills the session.
	// Letting tmux close the pane keeps the tail of the pane log.
	tmuxPaneCloseWait = time.Second
	tmuxPaneClosePoll = 50 * time.Millisecond
)

// activePTYs maps a tmux session to the SET of live ptmx of its in-progress
// web attaches, so the separate `resize` control dial (a different
// connection dispatched to tmuxShim.Resize) can find and pty.Setsize them.
// A session can have multiple concurrent attaches (e.g. two browser tabs on
// one agent), so this must be a set keyed by *os.File, not a single value:
// each Attach call registers/deregisters only its own ptmx, so one client
// detaching never clobbers another's live entry. Registered on Attach,
// deleted when that Attach returns; guarded by activePTYsMu.
var (
	activePTYsMu sync.Mutex
	activePTYs   = map[string]map[*os.File]struct{}{}
)

type Options struct {
	privateTmux  bool
	lease        *os.File
	IterationDir string
	Agent        string
	IterationID  string
	HardTimeoutS int
	// HardDeadline is an absolute RFC 3339 deadline. It supersedes
	// HardTimeoutS when supplied and is used by restart/adoption resync.
	HardDeadline string
	TmuxSession  string
	HarnessArgv  []string
	// ShimSock is the RPC socket path. Empty falls back to the legacy
	// <IterationDir>/shim.sock for backward compatibility.
	ShimSock string
}

// sockPath resolves the RPC socket, preferring the explicit ShimSock.
func (o Options) sockPath() string {
	if o.ShimSock != "" {
		return o.ShimSock
	}
	return filepath.Join(o.IterationDir, "shim.sock")
}

// Run executes one iteration and blocks until it finishes. Grace/sample periods
// use production defaults.
func Run(o Options) error {
	if o.TmuxSession != "" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		return runTmux(ctx, o, tmuxSessionPollInterval)
	}
	forceStop := make(chan struct{})
	signals := make(chan os.Signal, 1)
	runDone := make(chan struct{})
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(signals)
	go func() {
		select {
		case <-signals:
			close(forceStop)
		case <-runDone:
		}
	}()
	err := runProcessWithStop(o, 10*time.Second, 2*time.Second, forceStop)
	close(runDone)
	return err
}

// runWith exposes the SIGTERM grace and sampling periods for tests.
func runWith(o Options, grace, sample time.Duration) error {
	if o.TmuxSession != "" {
		return runTmux(context.Background(), o, sample)
	}
	return runProcessWithStop(o, grace, sample, nil)
}

type procShim struct {
	stopTimer         *time.Timer
	iterationID       string
	mu                sync.Mutex
	pid               int
	startedAt         string
	finished          bool
	result            *IterationResult
	cmd               *exec.Cmd
	watchdog          *deadlineWatchdog
	terminationReason string
}

func (s *procShim) SetHardDeadline(deadline string) error {
	s.mu.Lock()
	w := s.watchdog
	s.mu.Unlock()
	if w == nil {
		return fmt.Errorf("watchdog is not running")
	}
	return w.Set(deadline)
}

func (s *procShim) Status() StatusResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StatusResult{IterationID: s.iterationID, Running: !s.finished, PID: s.pid, StartedAt: s.startedAt}
}

func (s *procShim) Kill() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pid <= 0 || s.finished {
		return errHarnessNotStarted
	}
	if s.stopTimer != nil {
		return nil
	}
	if err := syscall.Kill(-s.pid, syscall.SIGTERM); err != nil {
		return err
	}
	s.stopTimer = time.AfterFunc(2*time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.pid > 0 {
			_ = syscall.Kill(-s.pid, syscall.SIGKILL)
		}
	})
	return nil
}

func (s *procShim) timeout(dir string, grace time.Duration, processDone <-chan struct{}) {
	s.mu.Lock()
	if s.pid == 0 {
		s.mu.Unlock()
		return
	}
	s.terminationReason = "hard_timeout"
	killGroup(dir, s.pid, syscall.SIGTERM)
	s.mu.Unlock()
	select {
	case <-processDone:
	case <-time.After(grace):
		s.mu.Lock()
		if s.pid > 0 {
			killGroup(dir, s.pid, syscall.SIGKILL)
		}
		s.mu.Unlock()
	}
}

func (s *procShim) Screen() (string, error) {
	return "", fmt.Errorf("screen is only available in interactive (tmux) mode")
}
func (s *procShim) SendKeys(SendKeysParams) error {
	return fmt.Errorf("send-keys is only available in interactive (tmux) mode")
}
func (s *procShim) Attach(net.Conn, AttachParams) error {
	return fmt.Errorf("attach is only available in interactive (tmux) mode")
}
func (s *procShim) Resize(ResizeParams) error {
	return fmt.Errorf("resize is only available in interactive (tmux) mode")
}

func (s *procShim) Report() ReportResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.finished {
		return ReportResult{Finished: false}
	}
	return ReportResult{Finished: true, Result: s.result}
}

// Record the group before exec while the bootstrap still holds the lease.
// The harness can close arbitrary descriptors without losing the fence.
func harnessCommand(argv []string, lease *os.File) *exec.Cmd {
	if lease == nil {
		return exec.Command(argv[0], argv[1:]...)
	}
	args := []string{"-c", `echo "$$" >&3 || exit 1; exec 3>&-; exec "$@"`, "tariboy-launch"}
	cmd := exec.Command("/bin/sh", append(args, argv...)...)
	cmd.ExtraFiles = []*os.File{lease}
	return cmd
}

func runProcessWithStop(
	o Options,
	grace, sample time.Duration,
	forceStop <-chan struct{},
) error {
	stdout, err := os.OpenFile(filepath.Join(o.IterationDir, "logs", "harness.stdout.log"),
		os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderr, err := os.OpenFile(filepath.Join(o.IterationDir, "logs", "harness.stderr.log"),
		os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer stderr.Close()

	// Bind the control socket before the harness exists: a shim without live
	// control must fail its launch rather than run a harness nobody can kill.
	s := &procShim{iterationID: o.IterationID}
	stopRPC, err := serveRPC(o.sockPath(), s)
	if err != nil {
		logShim(o.IterationDir, "ERROR %v", err)
		return err
	}
	defer stopRPC()

	logShim(o.IterationDir, "launch agent=%s iteration=%s argv=%q", o.Agent, o.IterationID, redactHarnessArgv(o.HarnessArgv))
	cmd := harnessCommand(o.HarnessArgv, o.lease)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		logShim(o.IterationDir, "ERROR start harness: %v", err)
		return err
	}
	pid := cmd.Process.Pid
	logShim(o.IterationDir, "started pid=%d", pid)

	s.mu.Lock()
	s.pid, s.startedAt, s.cmd = pid, formatTime(time.Now()), cmd
	s.mu.Unlock()

	// Resource sampler.
	var peakRSS int
	var lastCPUms int
	sampleStop := make(chan struct{})
	var sampleWG sync.WaitGroup
	sampleWG.Add(1)
	go func() {
		defer sampleWG.Done()
		tk := time.NewTicker(sample)
		defer tk.Stop()
		for {
			select {
			case <-sampleStop:
				return
			case <-tk.C:
				if cpu, ok := readCPUms(pid); ok {
					lastCPUms = cpu
				}
				if rss, ok := readVmRSS(pid); ok && rss > peakRSS {
					peakRSS = rss
				}
			}
		}
	}()

	deadline := initialDeadline(o)
	processDone := make(chan struct{})
	var forceStopDone chan struct{}
	if forceStop != nil {
		forceStopDone = make(chan struct{})
		go func() {
			defer close(forceStopDone)
			select {
			case <-forceStop:
				killGroup(o.IterationDir, pid, syscall.SIGKILL)
			case <-processDone:
			}
		}()
	}
	watchdog := newDeadlineWatchdog(deadline, func() {
		s.timeout(o.IterationDir, grace, processDone)
	})
	s.mu.Lock()
	s.watchdog = watchdog
	s.mu.Unlock()

	// Do not reap the leader before the remaining group is stopped. Its
	// unreaped PID pins the group identity across all concurrent stop paths.
	observeErr := waitChildExit(pid)
	s.mu.Lock()
	if s.stopTimer != nil {
		s.stopTimer.Stop()
	}
	s.pid = 0
	s.mu.Unlock()
	close(processDone)
	if forceStopDone != nil {
		<-forceStopDone
	}
	watchdog.Stop()
	killGroup(o.IterationDir, pid, syscall.SIGKILL)
	waitErr := cmd.Wait()
	close(sampleStop)
	sampleWG.Wait()
	if observeErr != nil {
		return fmt.Errorf("observe harness exit: %w", observeErr)
	}
	// Final sample (best-effort; the process may already be reaped).
	if cpu, ok := readCPUms(pid); ok && cpu > lastCPUms {
		lastCPUms = cpu
	}

	res := &IterationResult{
		IterationID: o.IterationID,
		ExitCode:    exitCode(waitErr),
		EndedAt:     formatTime(time.Now()),
		CPUMs:       lastCPUms,
		MemPeakKB:   peakRSS,
		OOM:         false,
	}
	s.mu.Lock()
	res.TerminationReason = s.terminationReason
	s.finished = true
	s.result = res
	s.mu.Unlock()

	return writeResult(o.IterationDir, res)
}

func runTmux(ctx context.Context, o Options, fallback time.Duration) error {
	statusPath := filepath.Join(o.IterationDir, "logs", tmuxExitStatusFilename)
	if err := os.Remove(statusPath); err != nil && !os.IsNotExist(err) {
		return errors.New("prepare tmux exit status")
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve shim executable: %w", err)
	}
	token, err := newSupervisorToken()
	if err != nil {
		logShim(o.IterationDir, "ERROR %v", err)
		return err
	}
	// Bind the control socket before the tmux session exists: a session
	// without live control must fail its launch rather than run a harness the
	// daemon can neither kill nor reattach.
	s := &tmuxShim{
		iterationID:     o.IterationID,
		session:         o.TmuxSession,
		iterationDir:    o.IterationDir,
		startedAt:       formatTime(time.Now()),
		supervisorToken: token,
		harnessExited:   make(chan struct{}),
	}
	sockPath := o.sockPath()
	stopRPC, err := serveRPC(sockPath, s)
	if err != nil {
		logShim(o.IterationDir, "ERROR %v", err)
		return err
	}
	defer stopRPC()

	// Replace the pane shell so the supervisor receives SIGHUP from tmux.
	command := tmuxSupervisorCommand(executable, o.TmuxSession, statusPath, o.HarnessArgv)
	if o.lease != nil {
		command = slices.Insert(command, 4, "--locked")
	}
	cmdStr := "exec " + shellJoin(command)
	logShim(o.IterationDir, "launch tmux agent=%s iteration=%s session=%s argv=%q", o.Agent, o.IterationID, o.TmuxSession, redactHarnessArgv(o.HarnessArgv))
	env := os.Environ()
	if o.privateTmux {
		// A dedicated server inherits this environment directly.
		env = nil
	}
	bootstrapWindowID, err := execCommand("tmux", tmuxBootstrapSessionArgs(o.TmuxSession, env)...).Output()
	if err != nil {
		// Surface the failure (e.g. "duplicate session") to shim.log before
		// returning, otherwise only the pre-flight "launch tmux" line is left and
		// the error is invisible to the operator.
		logShim(o.IterationDir, "ERROR tmux new-session session=%s: %v", o.TmuxSession, err)
		return fmt.Errorf("tmux new-session: %w", err)
	}
	bootstrapWindow := strings.TrimSpace(string(bootstrapWindowID))
	if bootstrapWindow == "" {
		return errors.New("tmux new-session: empty bootstrap window id")
	}
	if err := execCommand("tmux", "set-option", "-t", tmuxPaneTarget(o.TmuxSession), "history-limit", strconv.Itoa(defaultTmuxHistoryLimit)).Run(); err != nil {
		logShim(o.IterationDir, "ERROR tmux set-option session=%s: %v", o.TmuxSession, err)
		return fmt.Errorf("tmux set-option: %w", err)
	}
	if err := execCommand("tmux", "set-option", "-t", tmuxPaneTarget(o.TmuxSession), "mouse", "off").Run(); err != nil {
		logShim(o.IterationDir, "ERROR tmux set-option session=%s: %v", o.TmuxSession, err)
		return fmt.Errorf("tmux set-option: %w", err)
	}
	if err := execCommand("tmux", "new-window", "-e", tmuxSupervisorSockEnv+"="+sockPath, "-e", tmuxSupervisorTokenEnv+"="+token, "-t", tmuxPaneTarget(o.TmuxSession), cmdStr).Run(); err != nil {
		logShim(o.IterationDir, "ERROR tmux new-window session=%s: %v", o.TmuxSession, err)
		return fmt.Errorf("tmux new-window: %w", err)
	}
	s.mu.Lock()
	s.harnessWindow = true
	s.mu.Unlock()
	if err := execCommand("tmux", "kill-window", "-t", bootstrapWindow).Run(); err != nil {
		logShim(o.IterationDir, "ERROR tmux kill-window session=%s: %v", o.TmuxSession, err)
		return fmt.Errorf("tmux kill-window: %w", err)
	}
	if err := pipeTmuxLogs(o.TmuxSession, filepath.Join(o.IterationDir, "logs", "harness.stdout.log")); err != nil {
		logShim(o.IterationDir, "WARN tmux pipe logs unavailable")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchdog := newDeadlineWatchdog(initialDeadline(o), func() {
		s.mu.Lock()
		s.terminationReason = "hard_timeout"
		s.mu.Unlock()
		if err := KillTmuxSession(o.TmuxSession); err != nil {
			logShim(o.IterationDir, "kill tmux session %s: %v", o.TmuxSession, err)
		}
		cancel()
	})
	s.mu.Lock()
	s.watchdog = watchdog
	s.mu.Unlock()
	defer watchdog.Stop()

	tk := time.NewTicker(fallback)
	defer tk.Stop()
	endTmuxSession(o.IterationDir, o.TmuxSession, waitTmuxEnd(ctx, o.TmuxSession, s.harnessExited, tk.C))
	exitCode, statusErr := readTmuxExitStatus(statusPath)
	if statusErr != nil {
		exitCode = -1
		logShim(o.IterationDir, "ERROR tmux exit status category=%s", statusErr)
	}
	if err := os.Remove(statusPath); err != nil && !os.IsNotExist(err) {
		logShim(o.IterationDir, "ERROR tmux exit status category=cleanup_failed")
	}
	res := &IterationResult{IterationID: o.IterationID, ExitCode: exitCode, EndedAt: formatTime(time.Now())}
	s.mu.Lock()
	res.TerminationReason = s.terminationReason
	s.finished = true
	s.result = res
	s.mu.Unlock()
	return writeResult(o.IterationDir, res)
}

// endTmuxSession makes sure the session is gone before result.json is
// written. After a supervisor report it lets the pane close on its own for up
// to tmuxPaneCloseWait; after a cancellation it kills at once. An absent
// session is already stopped.
func endTmuxSession(iterDir, session string, end tmuxWaitEnd) {
	if end == tmuxEndSessionGone {
		return
	}
	if end == tmuxEndHarnessExited {
		// The supervisor is exiting; give tmux a moment to drain the pane and
		// close the session itself.
		deadline := time.Now().Add(tmuxPaneCloseWait)
		for {
			if !TmuxHasSession(session) {
				return
			}
			if !time.Now().Before(deadline) {
				break
			}
			time.Sleep(tmuxPaneClosePoll)
		}
	}
	if err := KillTmuxSession(session); err != nil {
		logShim(iterDir, "kill tmux session %s after %s: %v", session, end, err)
	}
}

// tmuxWaitEnd names why waitTmuxEnd returned.
type tmuxWaitEnd string

const (
	tmuxEndHarnessExited tmuxWaitEnd = "harness_exited"
	tmuxEndCanceled      tmuxWaitEnd = "canceled"
	tmuxEndSessionGone   tmuxWaitEnd = "session_gone"
)

// waitTmuxEnd blocks until the pane supervisor reports harness exit, ctx is
// canceled (SIGTERM or the hard-deadline watchdog), or a fallback tick finds
// the session gone. The tick covers a session killed from outside before the
// supervisor could report, and a supervisor that does not send the report.
func waitTmuxEnd(ctx context.Context, session string, harnessExited <-chan struct{}, fallback <-chan time.Time) tmuxWaitEnd {
	for {
		select {
		case <-harnessExited:
			return tmuxEndHarnessExited
		case <-ctx.Done():
			return tmuxEndCanceled
		case <-fallback:
			if !TmuxHasSession(session) {
				return tmuxEndSessionGone
			}
		}
	}
}

// redactHarnessArgv returns a log-only copy with tokenized local proxy URL path
// credentials removed. The original argv remains untouched for process and
// tmux execution. Keeping the path marker and suffix visible preserves useful
// launch diagnostics without disclosing the attribution credential.
func redactHarnessArgv(argv []string) []string {
	redacted := append([]string(nil), argv...)
	for i, arg := range redacted {
		redacted[i] = redactProxyTokenSegments(arg)
	}
	return redacted
}

func redactProxyTokenSegments(s string) string {
	const (
		marker      = "/_tariboy/"
		tokenPrefix = "sk-tariboy-"
		hexLength   = 48 // TokenRegistry mints 24 random bytes as lowercase hex.
		placeholder = "***"
	)
	needle := marker + tokenPrefix
	for searchFrom := 0; searchFrom < len(s); {
		rel := strings.Index(s[searchFrom:], needle)
		if rel < 0 {
			break
		}
		tokenStart := searchFrom + rel + len(marker)
		payloadStart := tokenStart + len(tokenPrefix)
		end := payloadStart + hexLength
		if end > len(s) || !isLowerHex(s[payloadStart:end]) ||
			(end < len(s) && isTokenIdentifierByte(s[end])) {
			searchFrom = payloadStart
			continue
		}
		s = s[:tokenStart] + placeholder + s[end:]
		searchFrom = tokenStart + len(placeholder)
	}
	return s
}

func isLowerHex(s string) bool {
	for i := range s {
		if (s[i] < '0' || s[i] > '9') && (s[i] < 'a' || s[i] > 'f') {
			return false
		}
	}
	return true
}

func isTokenIdentifierByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' ||
		b >= 'A' && b <= 'Z' || b == '-' || b == '_'
}

// deadlineWatchdog owns one resettable timer. Updates are absolute so a daemon
// can safely replay the persisted value after a restart; the newest value wins.
type deadlineWatchdog struct {
	mu      sync.Mutex
	updates chan time.Time
	stop    chan struct{}
	once    sync.Once
}

// initialDeadline returns the hard deadline the watchdog starts with: the
// persisted absolute deadline, else now + HardTimeoutS. A hard timeout of 0 or
// less means no hard timeout, in both the headless and the interactive path:
// it returns the zero time, which newDeadlineWatchdog treats as "never fire".
func initialDeadline(o Options) time.Time {
	if o.HardDeadline != "" {
		if d, err := parseInputTime(o.HardDeadline); err == nil {
			return d
		}
	}
	if o.HardTimeoutS > 0 {
		return time.Now().Add(time.Duration(o.HardTimeoutS) * time.Second)
	}
	return time.Time{} // no deadline
}

func newDeadlineWatchdog(deadline time.Time, fire func()) *deadlineWatchdog {
	w := &deadlineWatchdog{updates: make(chan time.Time, 1), stop: make(chan struct{})}
	go func() {
		// arm (re)sets the timer to fire at d. A zero d means "no deadline":
		// the timer is left stopped so it never fires, but the goroutine keeps
		// listening so a later Set() can still arm a real deadline. This is how
		// a hard timeout of 0 opts out of the hard-timeout watchdog.
		arm := func(t *time.Timer, d time.Time) {
			if !t.Stop() {
				select {
				case <-t.C:
				default:
				}
			}
			if d.IsZero() {
				return
			}
			wait := time.Until(d)
			if wait < 0 {
				wait = 0
			}
			t.Reset(wait)
		}
		t := time.NewTimer(time.Hour) // placeholder; immediately (re)armed by arm below
		defer t.Stop()
		arm(t, deadline)
		for {
			select {
			case <-w.stop:
				return
			case d := <-w.updates:
				arm(t, d)
			case <-t.C:
				fire()
				return
			}
		}
	}()
	return w
}

func (w *deadlineWatchdog) Set(deadline string) error {
	d, err := parseInputTime(deadline)
	if err != nil {
		return fmt.Errorf("parse hard deadline: %w", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.stop:
		return fmt.Errorf("watchdog is stopped")
	default:
	}
	select {
	case <-w.updates:
	default:
	}
	w.updates <- d
	return nil
}

func (w *deadlineWatchdog) Stop() { w.once.Do(func() { close(w.stop) }) }

func tmuxBootstrapSessionArgs(session string, env []string) []string {
	args := []string{"new-session", "-d", "-P", "-F", "#{window_id}", "-s", session}
	for _, kv := range env {
		if kv == "" || strings.HasPrefix(kv, "=") {
			continue
		}
		args = append(args, "-e", kv)
	}
	return args
}

func shellJoin(argv []string) string {
	quoted := make([]string, 0, len(argv))
	for _, arg := range argv {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func tmuxSupervisorCommand(executable, session, statusPath string, argv []string) []string {
	command := []string{executable, TmuxSupervisorMode, session, statusPath, "--"}
	return append(command, argv...)
}

func readTmuxExitStatus(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return -1, errTmuxExitStatusMissing
		}
		return -1, errTmuxExitStatusUnreadable
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
	}
	if len(data) == 0 {
		return -1, errTmuxExitStatusInvalid
	}
	for _, b := range data {
		if b < '0' || b > '9' {
			return -1, errTmuxExitStatusInvalid
		}
	}
	status, err := strconv.ParseUint(string(data), 10, 8)
	if err != nil {
		return -1, errTmuxExitStatusInvalid
	}
	return int(status), nil
}

func pipeTmuxLogs(session, path string) error {
	cmd := "cat >> " + shellQuote(path)
	return execCommand("tmux", "pipe-pane", "-o", "-t", tmuxPaneTarget(session), cmd).Run()
}

type tmuxShim struct {
	iterationID       string
	mu                sync.Mutex
	session           string
	iterationDir      string
	startedAt         string
	finished          bool
	result            *IterationResult
	watchdog          *deadlineWatchdog
	terminationReason string
	// harnessExited closes when the pane supervisor reports that it recorded
	// the harness exit status.
	harnessExited   chan struct{}
	harnessExitOnce sync.Once
	// harnessWindow is set once the harness window exists; Kill before that
	// returns errHarnessNotStarted.
	harnessWindow bool
	// harnessPID is the pid the pane supervisor reported in harness_started,
	// 0 before that report and after harness_exited. The supervisor keeps the
	// harness unreaped until it exits, so the pid is not reused meanwhile.
	harnessPID int
	// supervisorToken is the random token of this shim run, given to its
	// pane supervisor. Reports with another token come from a supervisor of
	// an earlier run on the same agent socket.
	supervisorToken string
}

var errForeignSupervisor = errors.New("report from another supervisor")

func newSupervisorToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("supervisor token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// ownReport reports whether token is this run's; a foreign report is logged.
func (s *tmuxShim) ownReport(method, token string) bool {
	if s.supervisorToken != "" && token == s.supervisorToken {
		return true
	}
	logShim(s.iterationDir, "WARN ignore %s from another supervisor", method)
	return false
}

// HarnessExited records the pane supervisor's exit report. Repeated reports
// are harmless.
func (s *tmuxShim) HarnessExited(token string) error {
	if !s.ownReport(MethodHarnessExited, token) {
		return errForeignSupervisor
	}
	s.mu.Lock()
	s.harnessPID = 0
	s.mu.Unlock()
	s.harnessExitOnce.Do(func() { close(s.harnessExited) })
	return nil
}

// HarnessStarted records the harness pid from the pane supervisor. A report
// after the exit report is ignored.
func (s *tmuxShim) HarnessStarted(pid int, token string) error {
	if !s.ownReport(MethodHarnessStarted, token) {
		return errForeignSupervisor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.harnessExited:
	default:
		s.harnessPID = pid
	}
	return nil
}

func (s *tmuxShim) SetHardDeadline(deadline string) error {
	s.mu.Lock()
	w := s.watchdog
	s.mu.Unlock()
	if w == nil {
		return fmt.Errorf("watchdog is not running")
	}
	return w.Set(deadline)
}

func (s *tmuxShim) Status() StatusResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StatusResult{IterationID: s.iterationID, Running: !s.finished, PID: s.harnessPID, StartedAt: s.startedAt}
}

func (s *tmuxShim) Kill() error {
	s.mu.Lock()
	started := s.harnessWindow
	s.mu.Unlock()
	if !started {
		return errHarnessNotStarted
	}
	return KillTmuxSession(s.session)
}

func tmuxSessionTarget(name string) string { return "=" + name }

func tmuxPaneTarget(name string) string { return "=" + name + ":" }

// TmuxHasSession reports whether the exact named session exists.
func TmuxHasSession(name string) bool {
	return execCommand("tmux", "has-session", "-t", tmuxSessionTarget(name)).Run() == nil
}

// KillTmuxSession removes exactly session. The pane supervisor owns harness
// termination; this process never looks up or signals a reusable pane PID.
func KillTmuxSession(session string) error {
	exists, err := tmuxSessionExists(session)
	if err != nil {
		return fmt.Errorf("check tmux session: %w", err)
	}
	if !exists {
		return nil
	}
	output, err := execCommand("tmux", "kill-session", "-t", tmuxSessionTarget(session)).CombinedOutput()
	if err == nil {
		return nil
	}
	stillExists, checkErr := tmuxSessionExists(session)
	if checkErr != nil {
		return errors.Join(tmuxCommandError("kill session", err, output), fmt.Errorf("recheck tmux session: %w", checkErr))
	}
	if !stillExists {
		return nil
	}
	return tmuxCommandError("kill session", err, output)
}

func tmuxSessionExists(session string) (bool, error) {
	output, err := execCommand("tmux", "list-sessions", "-F", "#{session_name}").CombinedOutput()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && strings.HasPrefix(strings.TrimSpace(string(output)), "no server running on ") {
			return false, nil
		}
		return false, tmuxCommandError("list sessions", err, output)
	}
	for _, listed := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if listed == session {
			return true, nil
		}
	}
	return false, nil
}

func tmuxCommandError(action string, err error, output []byte) error {
	if detail := strings.TrimSpace(string(output)); detail != "" {
		return fmt.Errorf("tmux %s: %w: %s", action, err, detail)
	}
	return fmt.Errorf("tmux %s: %w", action, err)
}

func isNonTerminalStdinError(err error) bool {
	return errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENODEV)
}

// RunTmuxSupervisor owns one harness process until it is reaped. Keeping the
// process-group leader unreaped makes its group identity stable until this
// owner either observes normal exit or terminates the group itself.
func RunTmuxSupervisor(_ string, statusPath string, argv []string) error {
	return runTmuxSupervisor(statusPath, argv, nil)
}

func runTmuxSupervisor(statusPath string, argv []string, lease *os.File) (retErr error) {
	if len(argv) == 0 {
		return errors.New("tmux supervisor requires a harness command")
	}
	events := make(chan os.Signal, 1)
	signal.Notify(events, syscall.SIGHUP)
	defer signal.Stop(events)

	exitSock := os.Getenv(tmuxSupervisorSockEnv)
	token := os.Getenv(tmuxSupervisorTokenEnv)
	cmd, err := newTmuxHarnessCommand(argv, lease)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start harness: %w", err)
	}
	pid := cmd.Process.Pid
	notifyHarnessStarted(exitSock, token, pid)
	reaped := false
	defer func() {
		if retErr == nil || reaped {
			return
		}
		if err := signalTmuxGroup(pid, syscall.SIGKILL); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("final harness cleanup: %w", err))
		}
	}()

	if err := awaitTmuxHarnessExit(pid, events); err != nil {
		return err
	}
	if err := signalTmuxGroup(pid, syscall.SIGKILL); err != nil {
		return fmt.Errorf("clean up harness group: %w", err)
	}
	status, err := reapTmuxHarness(pid)
	if err != nil {
		return err
	}
	reaped = true
	if err := writeTmuxExitStatus(statusPath, waitStatusExitCode(status)); err != nil {
		return err
	}
	notifyHarnessExited(exitSock, token)
	return nil
}

// newTmuxHarnessCommand builds the harness command in its own process group,
// without the supervisor's socket and token, and hands it the foreground of a
// terminal stdin.
func newTmuxHarnessCommand(argv []string, lease *os.File) (*exec.Cmd, error) {
	cmd := harnessCommand(argv, lease)
	cmd.Env = envWithout(envWithout(os.Environ(), tmuxSupervisorSockEnv), tmuxSupervisorTokenEnv)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdinFD := int(os.Stdin.Fd())
	if _, err := unix.IoctlGetInt(stdinFD, unix.TIOCGPGRP); err == nil {
		// Foreground performs setpgid and TIOCSPGRP in the child before exec,
		// closing the race where an interactive harness reads before a parent-side
		// tcsetpgrp. The supervisor never reads the terminal again, so no restore is
		// needed before it writes status and exits.
		cmd.SysProcAttr.Foreground = true
		cmd.SysProcAttr.Ctty = stdinFD
	} else if !isNonTerminalStdinError(err) {
		return nil, fmt.Errorf("inspect harness terminal: %w", err)
	}
	return cmd, nil
}

// awaitTmuxHarnessExit returns once the harness leader has exited, on its own
// or after a SIGHUP in events ended it. The leader stays unreaped.
func awaitTmuxHarnessExit(pid int, events <-chan os.Signal) error {
	// Hidden supervisor mode starts no other child before or after cmd.Start.
	exited := make(chan error, 1)
	go func() { exited <- waitTmuxChildExit(pid) }()
	select {
	case err := <-exited:
		if err != nil {
			return fmt.Errorf("observe harness exit: %w", err)
		}
		return nil
	case <-events:
		return terminateTmuxHarness(pid, exited)
	}
}

// terminateTmuxHarness sends SIGTERM to the group and escalates to SIGKILL when
// the leader does not exit within tmuxTermWait.
func terminateTmuxHarness(pid int, exited <-chan error) error {
	if err := signalTmuxGroup(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("terminate harness: %w", err)
	}
	select {
	case err := <-exited:
		if err != nil {
			return fmt.Errorf("observe harness exit after SIGTERM: %w", err)
		}
		return nil
	case <-time.After(tmuxTermWait):
	}
	if err := signalTmuxGroup(pid, syscall.SIGKILL); err != nil {
		return fmt.Errorf("kill harness: %w", err)
	}
	select {
	case err := <-exited:
		if err != nil {
			return fmt.Errorf("observe harness exit after SIGKILL: %w", err)
		}
		return nil
	case <-time.After(tmuxKillWait):
		return errors.New("observe harness exit after SIGKILL: deadline exceeded")
	}
}

// reapTmuxHarness waits for the exited leader. On an error the leader may
// still be unreaped.
func reapTmuxHarness(pid int) (syscall.WaitStatus, error) {
	var status syscall.WaitStatus
	var waited int
	var err error
	for {
		waited, err = reapTmuxChild(pid, &status, 0, nil)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return status, fmt.Errorf("reap harness: %w", err)
	}
	if waited != pid {
		return status, errors.New("reap harness: wait returned without child")
	}
	return status, nil
}

// notifyHarnessExited tells the outer shim that the exit status is recorded,
// so it stops waiting for the session to end. The report is best-effort: an
// unreachable socket or an older shim without the method leaves the shim on
// its has-session fallback, which still ends the wait.
func notifyHarnessExited(sock, token string) {
	if sock == "" {
		return
	}
	client, err := ConnectTimeout(sock, tmuxExitNotifyTimeout)
	if err != nil {
		return
	}
	client.Timeout = tmuxExitNotifyTimeout
	_ = client.NotifyHarnessExited(token) // best-effort; the shim's has-session fallback ends its wait
}

// notifyHarnessStarted tells the outer shim the harness pid for the stall
// probe. The report is best-effort: without it the shim reports pid 0 and the
// probe keeps the stalled state.
func notifyHarnessStarted(sock, token string, pid int) {
	if sock == "" {
		return
	}
	client, err := ConnectTimeout(sock, tmuxExitNotifyTimeout)
	if err != nil {
		return
	}
	client.Timeout = tmuxExitNotifyTimeout
	_ = client.NotifyHarnessStarted(pid, token) // best-effort; an older shim answers -32601
}

// envWithout returns base without any key= entry.
func envWithout(base []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base))
	for _, item := range base {
		if !strings.HasPrefix(item, prefix) {
			out = append(out, item)
		}
	}
	return out
}

func signalTmuxGroup(pid int, signal syscall.Signal) error {
	err := killTmuxGroup(-pid, signal)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func waitStatusExitCode(status syscall.WaitStatus) int {
	if status.Signaled() {
		return 128 + int(status.Signal())
	}
	return status.ExitStatus()
}

func writeTmuxExitStatus(path string, status int) error {
	tmp := path + ".tmp." + strconv.Itoa(os.Getpid())
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(status)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Resize retargets ALL live PTYs of in-progress web attaches for this
// session. The resize arrives on a separate control connection, so it looks
// the ptmxes up in activePTYs rather than sharing state with Attach
// directly. tmux forces a session to the smallest attached client, and
// `window-size latest` (set in Attach) makes the most-recently-active client
// dictate; sizing every registered PTY keeps every client's own Resize call
// working instead of only the most recent attacher's.
//
// Setsize calls are made while holding activePTYsMu: resizes are rare and
// the set is small, so the simplicity of not snapshotting outweighs the
// (negligible) extra time other goroutines may wait on the lock.
func (s *tmuxShim) Resize(p ResizeParams) error {
	activePTYsMu.Lock()
	defer activePTYsMu.Unlock()
	set := activePTYs[s.session]
	if len(set) == 0 {
		return fmt.Errorf("no active terminal for session %s", s.session)
	}
	ws := &pty.Winsize{Cols: uint16(p.Cols), Rows: uint16(p.Rows)}
	var firstErr error
	for ptmx := range set {
		if err := pty.Setsize(ptmx, ws); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Attach runs `tmux attach-session` inside a real PTY and bridges bytes between
// the shim socket connection and the PTY until either side closes. It takes
// over conn and returns when the stream ends.
//
// Teardown detaches the client only: it kills the `tmux attach` client process
// and closes the ptmx, but NEVER runs `kill-session` — detaching a browser tab
// must not destroy the running agent's session.
func (s *tmuxShim) Attach(conn net.Conn, p AttachParams) error {
	// Harden against depending on the caller's teardown: if the session ends
	// on its own, the pane→conn copy unblocks (ptmx EOF) and this func
	// returns, but the conn→pty copy is still blocked on conn.Read. Closing
	// conn here unblocks it unconditionally instead of relying on
	// serveConn's own `defer conn.Close()` running after we return. Harmless
	// double-close alongside that defer.
	defer conn.Close()

	// The RPC protocol acknowledges the raw tunnel before Attach starts the
	// tmux client. Reject a session that is already gone before spawning
	// `attach-session`: otherwise tmux writes "no sessions" into the PTY, that
	// diagnostic leaks into xterm, and the browser mistakes the short-lived
	// tunnel for a transport failure. A session can still disappear after this
	// check, but the daemon reports the resulting PTY EOF as a terminal outcome,
	// so the frontend will not retry it.
	if err := execCommand("tmux", "has-session", "-t", tmuxSessionTarget(s.session)).Run(); err != nil {
		logShim(s.iterationDir, "ERROR terminal attach category=session_missing session=%s", s.session)
		return fmt.Errorf("tmux session %s is not running: %w", s.session, err)
	}

	// Most-recently-active client dictates geometry.
	_ = execCommand("tmux", "set-option", "-t", tmuxPaneTarget(s.session), "window-size", "latest").Run() // convenience only; tmux without the option still works
	cmd := execCommand("tmux", "-u", "attach-session", "-t", tmuxSessionTarget(s.session))
	cmd.Env = envWithOverride(os.Environ(), "TERM", "xterm-256color")
	// Keep attach-client diagnostics out of the terminal byte stream. Pane
	// output still arrives on the attach client's stdout through the PTY, but
	// tmux process errors (notably "no sessions" if the session disappears
	// after the preflight above) are written to stderr and discarded here.
	// Setting this before StartWithSize is intentional: the PTY helper only
	// assigns stderr to the tty when cmd.Stderr is nil.
	cmd.Stderr = io.Discard
	size := &pty.Winsize{Cols: uint16(p.Cols), Rows: uint16(p.Rows)}
	if size.Cols == 0 {
		size.Cols = 80
	}
	if size.Rows == 0 {
		size.Rows = 24
	}
	ptmx, err := pty.StartWithSize(cmd, size)
	if err != nil {
		logShim(s.iterationDir, "ERROR terminal attach category=start_failed session=%s", s.session)
		return err
	}
	activePTYsMu.Lock()
	if activePTYs[s.session] == nil {
		activePTYs[s.session] = map[*os.File]struct{}{}
	}
	activePTYs[s.session][ptmx] = struct{}{}
	activePTYsMu.Unlock()
	defer func() {
		activePTYsMu.Lock()
		delete(activePTYs[s.session], ptmx)
		if len(activePTYs[s.session]) == 0 {
			delete(activePTYs, s.session)
		}
		activePTYsMu.Unlock()
		// Closing the ptmx unblocks whichever io.Copy is still running so
		// neither goroutine leaks. Kill the attach client (detach); never
		// kill-session.
		_ = ptmx.Close()
		if cmd.Process != nil {
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				logShim(s.iterationDir, "kill tmux attach client: %v", err)
			}
			_, _ = cmd.Process.Wait()
		}
	}()
	// Buffered so the second (still-blocked) goroutine can send without a
	// receiver and exit cleanly once its copy unblocks.
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(conn, ptmx); done <- struct{}{} }() // pane → browser
	go func() { _, _ = io.Copy(ptmx, conn); done <- struct{}{} }() // browser → pane
	<-done                                                         // first side to close ends the stream
	return nil
}

func envWithOverride(base []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	for _, item := range base {
		if !strings.HasPrefix(item, prefix) {
			out = append(out, item)
		}
	}
	return append(out, prefix+value)
}

// captureArgs builds `tmux capture-pane` args: -e keeps SGR escapes so the UI
// can render color; -p prints to stdout; -S -<n> includes n lines of scrollback.
func captureArgs(session string, scrollback int) []string {
	return []string{"capture-pane", "-e", "-p", "-S", "-" + strconv.Itoa(scrollback), "-t", tmuxPaneTarget(session)}
}

func (s *tmuxShim) Screen() (string, error) {
	out, err := execCommand("tmux", captureArgs(s.session, 200)...).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// sendKeysCommands turns a SendKeysParams into the ordered list of tmux
// send-keys argument vectors. Items are sent raw (no trailing Enter): a text
// item via `-l -- <text>`, a named key via `-- <key>`. The legacy Keys string
// path preserves the old behavior: `-- <keys> Enter`.
func sendKeysCommands(session string, p SendKeysParams) [][]string {
	if len(p.Items) > 0 {
		out := make([][]string, 0, len(p.Items))
		for _, it := range p.Items {
			if it.Key != "" {
				out = append(out, []string{"send-keys", "-t", tmuxPaneTarget(session), "--", it.Key})
			} else {
				out = append(out, []string{"send-keys", "-t", tmuxPaneTarget(session), "-l", "--", it.Text})
			}
		}
		return out
	}
	return [][]string{{"send-keys", "-t", tmuxPaneTarget(session), "--", p.Keys, "Enter"}}
}

func (s *tmuxShim) SendKeys(p SendKeysParams) error {
	for _, args := range sendKeysCommands(s.session, p) {
		if err := execCommand("tmux", args...).Run(); err != nil {
			return err
		}
	}
	return nil
}

func (s *tmuxShim) Report() ReportResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.finished {
		return ReportResult{Finished: false}
	}
	return ReportResult{Finished: true, Result: s.result}
}

// serveRPC listens on sockPath and returns a stop func that closes the listener
// and removes the socket. Callers bind before they start the harness or create
// the tmux session: a bind failure is fatal, because a harness without its
// control socket could not be killed, inspected, or reattached.
func serveRPC(sockPath string, h Handler) (func(), error) {
	l, err := netListenUnix(sockPath)
	if err != nil {
		return nil, fmt.Errorf("bind shim rpc socket: %w", err)
	}
	go Serve(l, h)
	return func() {
		l.Close()
	}, nil
}

// killGroup signals the process group led by pid. The group may already have
// exited (ESRCH), which is not worth a line.
func killGroup(iterDir string, pid int, sig syscall.Signal) {
	if err := syscall.Kill(-pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		logShim(iterDir, "signal process group %d with %v: %v", pid, sig, err)
	}
}

// logShim appends a timestamped line to <iterDir>/logs/shim.log. The shim's own
// stdout/stderr are detached (nil), so this file is the shim's audit trail:
// the harness command it launched and any RPC/bind problems.
func logShim(iterDir, format string, args ...any) {
	if iterDir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(iterDir, "logs", "shim.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s "+format+"\n", append([]any{formatTime(time.Now())}, args...)...)
}

func writeResult(dir string, res *IterationResult) error {
	return writeReport(dir, "result.json", res)
}

func writeReport(dir, name string, res *IterationResult) error {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

func exitCode(waitErr error) int {
	if waitErr == nil {
		return 0
	}
	if ee, ok := waitErr.(*exec.ExitError); ok {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ws.ExitStatus()
		}
	}
	return 1
}

// readCPUms returns cumulative utime+stime of pid in milliseconds.
func readCPUms(pid int) (int, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	// Fields 14 (utime) and 15 (stime) follow the comm field, which is
	// parenthesised and may contain spaces; split after the last ')'.
	s := string(data)
	close := strings.LastIndex(s, ")")
	if close < 0 {
		return 0, false
	}
	fields := strings.Fields(s[close+1:])
	// After ')', field index 0 is state; utime is index 11, stime index 12.
	if len(fields) < 13 {
		return 0, false
	}
	utime, err1 := strconv.Atoi(fields[11])
	stime, err2 := strconv.Atoi(fields[12])
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return (utime + stime) * 1000 / userHZ, true
}

// readVmRSS returns the resident set size of pid in kB.
func readVmRSS(pid int) (int, bool) {
	f, err := os.Open(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.Atoi(fields[1]); err == nil {
					return kb, true
				}
			}
		}
	}
	return 0, false
}
