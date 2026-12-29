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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/next/core/internal/logindex"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
	"golang.org/x/sys/unix"
)

const userHZ = 100 // Linux USER_HZ; cpu_ms = ticks * 1000 / userHZ.

const (
	tmuxExitStatusFilename = "harness.exit-status"
	TmuxSupervisorMode     = "__tmux-supervisor"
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
	// tmuxExitNotifyTimeout bounds the supervisor's best-effort exit report.
	tmuxExitNotifyTimeout = time.Second
)

var (
	errTmuxExitStatusMissing    = errors.New("missing")
	errTmuxExitStatusUnreadable = errors.New("unreadable")
	errTmuxExitStatusInvalid    = errors.New("invalid")
)

var (
	waitTmuxChildExit = waitChildExit
	killTmuxGroup     = syscall.Kill
	reapTmuxChild     = syscall.Wait4
	// tmuxTermWait and tmuxKillWait bound how long RunTmuxSupervisor waits
	// for the harness after SIGTERM and after SIGKILL; tests shorten them.
	tmuxTermWait = 2 * time.Second
	tmuxKillWait = 2 * time.Second
)

type deadlineWatchdog struct {
	mu      sync.Mutex
	updates chan time.Time
	stop    chan struct{}
	once    sync.Once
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

type processShim struct {
	telemetry         *observe.Buffer
	iterationID       string
	mu                sync.Mutex
	h                 harnesskit.Harness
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

	// harnessPID holds the exec group leader or the supervised child,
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
func (s *processShim) ownReport(method, token string) bool {
	if s.supervisorToken != "" && token == s.supervisorToken {
		return true
	}
	logShim(s.iterationDir, "WARN ignore %s from another supervisor", method)
	return false
}

// HarnessExited records the pane supervisor's exit report. Repeated reports
// are harmless.
func (s *processShim) HarnessExited(token string) error {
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
func (s *processShim) HarnessStarted(pid int, token string) error {
	if !s.ownReport(MethodHarnessStarted, token) {
		return errForeignSupervisor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.harnessExited:
	default:
		s.recordProcessStart(pid)
	}
	return nil
}

// A short command can finish before the daemon's first status poll.
func (s *processShim) recordProcessStart(pid int) {
	s.harnessPID = pid
	if s.iterationDir != "" && pid > 0 {
		if err := os.WriteFile(filepath.Join(s.iterationDir, "process.started"), []byte(s.iterationID), 0600); err != nil {
			logShim(s.iterationDir, "cannot record harness startup")
		}
	}
}

func (s *processShim) SetHardDeadline(deadline string) error {
	s.mu.Lock()
	w := s.watchdog
	s.mu.Unlock()
	if w == nil {
		return fmt.Errorf("watchdog is not running")
	}
	return w.Set(deadline)
}

func (s *processShim) Status() StatusResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StatusResult{IterationID: s.iterationID, Running: !s.finished, PID: s.harnessPID, StartedAt: s.startedAt}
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
	cmd := harnesskit.ProcessCommand(argv, lease)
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
	_ = client.NotifyHarnessExited(token) // best-effort; HarnessKit also monitors the pane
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

func (s *processShim) Report() ReportResult {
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

// logShim appends a timestamped line to <iterDir>/logs/shim.log. The shim's own
// stdout/stderr are detached (nil), so this file is the shim's audit trail:
// process lifecycle and control errors.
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

func waitTmuxLog(dir, logPath string) {
	// pipe-pane drains asynchronously after the supervisor and pane exit.
	for range 100 {
		if _, err := os.Stat(logPath + ".done"); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	logShim(dir, "WARN tmux log drain timed out, journal may be incomplete")
}

func runProcess(ctx context.Context, c SessionConfig) error {
	ctx, buffer := c.Telemetry.open(ctx)
	s := &processShim{telemetry: buffer, iterationID: c.Run, iterationDir: c.Dir, startedAt: formatTime(time.Now())}
	cfg := c.Config
	terminal := harnesskit.DescribeMode(cfg.Mode).Terminal
	logPath := filepath.Join(c.Dir, "logs", "harness.stdout.log")
	if terminal {
		if err := s.supervise(&cfg, c.Socket, logPath); err != nil {
			return err
		}
	} else {
		stdout, err := logindex.Create(logPath)
		if err != nil {
			return err
		}
		defer stdout.Close()
		stderr, err := logindex.Create(filepath.Join(c.Dir, "logs", "harness.stderr.log"))
		if err != nil {
			return err
		}
		defer stderr.Close()
		cfg.Stdout, cfg.Stderr = stdout, stderr
	}
	launch, end := buffer.Begin(ctx, "shim.process.start")
	h, err := harnesskit.New(cfg)
	if err != nil {
		end(err)
		return err
	}
	defer h.Close()
	s.h = h
	ctx, cancel := context.WithCancel(launch)
	defer cancel()
	s.watchdog = newDeadlineWatchdog(c.Deadline, func() {
		s.mu.Lock()
		s.terminationReason = "hard_timeout"
		s.mu.Unlock()
		cancel()
	})
	defer s.watchdog.Stop()
	stopRPC, err := serveRPC(c.Socket, s)
	if err != nil {
		end(err)
		logShim(c.Dir, "ERROR bind shim rpc socket")
		return err
	}
	defer stopRPC()
	defer context.AfterFunc(ctx, func() { h.Cancel() })()
	res := &IterationResult{IterationID: c.Run, ExitCode: -1}
	start, finish := buffer.Begin(ctx, "shim.harness.start")
	err = h.Start(start)
	finish(err)
	end(err)
	if err != nil {
		res.TerminationReason = "harness startup failed"
	} else {
		st := h.Status()
		s.mu.Lock()
		if !terminal {
			s.recordProcessStart(st.PID)
		}
		s.mu.Unlock()
		logShim(c.Dir, "started %s pid=%d", cfg.Mode, st.PID)
		s.wait(res)
		if terminal {
			waitTmuxLog(c.Dir, logPath)
		}
	}
	s.mu.Lock()
	s.harnessPID, s.finished, s.result = 0, true, res
	if s.terminationReason != "" {
		res.TerminationReason = s.terminationReason
	}
	res.EndedAt = formatTime(time.Now())
	s.mu.Unlock()
	logShim(c.Dir, "exit %d %s", res.ExitCode, res.TerminationReason)
	return writeResult(c.Dir, res)
}

func (s *processShim) wait(res *IterationResult) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case _, ok := <-s.h.Events():
			if !ok {
				res.ExitCode = s.h.Status().ExitCode
				return
			}
		case <-ticker.C:
			pid := s.Status().PID
			if pid > 0 {
				if cpu, ok := readCPUms(pid); ok {
					res.CPUMs = cpu
				}
				if rss, ok := readVmRSS(pid); ok {
					res.MemPeakKB = max(res.MemPeakKB, rss)
				}
			}
		}
	}
}

func (s *processShim) supervise(cfg *harnesskit.Config, socket, logPath string) error {
	path := filepath.Join(s.iterationDir, "logs", tmuxExitStatusFilename)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return errors.New("prepare tmux exit status")
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	token, err := newSupervisorToken()
	if err != nil {
		return err
	}
	s.supervisorToken = token
	s.harnessExited = make(chan struct{})
	session := "tariboy-" + s.iterationID
	cfg.Tmux = &harnesskit.TerminalConfig{
		Session: session, LogCommand: []string{bin, TmuxSupervisorMode, "--log", logPath}, Exited: s.harnessExited,
		ExitCode:   func() (int, error) { return readTmuxExitStatus(path) },
		Supervisor: []string{bin, TmuxSupervisorMode, session, path, "--locked", "--"},
		Env:        []string{tmuxSupervisorSockEnv + "=" + socket, tmuxSupervisorTokenEnv + "=" + token},
	}
	return nil
}

func (s *processShim) Kill() error                 { return s.h.Cancel() }
func (s *processShim) Screen() (string, error)     { return s.h.Screen() }
func (s *processShim) Resize(p ResizeParams) error { return s.h.Resize(p.Cols, p.Rows) }
func (s *processShim) SendKeys(p SendKeysParams) error {
	if len(p.Items) > 0 {
		return s.h.SendKeys(p.Items)
	}
	return s.h.Send(p.Keys)
}

func (s *processShim) Attach(conn net.Conn, p AttachParams) error {
	terminal, err := s.h.Attach(p.Cols, p.Rows)
	if err != nil {
		return err
	}
	defer terminal.Close()
	done := make(chan error, 2)
	go func() { _, err := io.Copy(conn, terminal); done <- err }()
	go func() { _, err := io.Copy(terminal, conn); done <- err }()
	return <-done
}
