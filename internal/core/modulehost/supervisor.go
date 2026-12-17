package modulehost

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/tidy"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// SpawnSpec is everything the runner needs to launch one module process.
type SpawnSpec struct {
	Name   string
	Exec   string // absolute path to the module executable (already symlink-resolved via ResolveExec)
	Dir    string // working dir
	Socket string // unix socket the module must listen on
	Env    []string
}

// HandshakeResult carries the module's first stdout line (or a read error).
type HandshakeResult struct {
	Line []byte
	Err  error
}

// ProcHandle is a running module process. Done() closes when it exits.
type ProcHandle interface {
	Handshake() <-chan HandshakeResult
	Done() <-chan struct{}
	Stop(grace time.Duration) error
	Pid() int
}

// Runner starts a module process. execRunner is the real one; tests fake it.
type Runner interface {
	Start(spec SpawnSpec, logw io.Writer) (ProcHandle, error)
}

// ResolveExec is the symlink-safe gate for what the daemon will exec.
// Manifest.Validate is a string-only check; it cannot see
// through symlinks. ResolveExec resolves both the module dir and the exec to their
// real paths and refuses any exec whose real path escapes the real module dir (e.g.
// a symlink to /bin/sh). The caller (host) passes the returned absolute path as
// SpawnSpec.Exec.
func ResolveExec(moduleDir, exec string) (string, error) {
	realDir, err := filepath.EvalSymlinks(moduleDir)
	if err != nil {
		return "", fmt.Errorf("resolve module dir %q: %w", moduleDir, err)
	}
	real, err := filepath.EvalSymlinks(filepath.Join(realDir, exec))
	if err != nil {
		return "", fmt.Errorf("resolve exec %q: %w", exec, err)
	}
	rel, err := filepath.Rel(realDir, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("module exec %q resolves to %q, outside module dir %q", exec, real, realDir)
	}
	return real, nil
}

type execRunner struct{}

// NewExecRunner returns the real os/exec + setsid runner.
func NewExecRunner() Runner { return execRunner{} }

func (execRunner) Start(spec SpawnSpec, logw io.Writer) (ProcHandle, error) {
	// Serialise all writes to the module log so the stderr copier and the
	// stdout tee cannot race.
	safe := &syncWriter{w: logw}
	cmd := exec.Command(spec.Exec)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // own process group
	cmd.Stderr = safe
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &execHandle{
		pid:  cmd.Process.Pid,
		hs:   make(chan HandshakeResult, 1),
		done: make(chan struct{}),
	}
	go h.readHandshake(stdout, safe)
	go func() {
		_ = cmd.Wait() // reaper only: an ExitError is the normal outcome of a stop; the handshake and done channel report state
		close(h.done)
	}()
	return h, nil
}

type execHandle struct {
	pid  int
	hs   chan HandshakeResult
	done chan struct{}
}

func (h *execHandle) Handshake() <-chan HandshakeResult { return h.hs }
func (h *execHandle) Done() <-chan struct{}             { return h.done }
func (h *execHandle) Pid() int                          { return h.pid }

// maxHandshakeLine bounds the handshake read (readHandshake below) so a
// module that streams data with no newline during the handshake window
// cannot balloon daemon memory.
const maxHandshakeLine = 64 * 1024

// readHandshake sends the first stdout line, then tees the rest to the log file.
func (h *execHandle) readHandshake(stdout io.Reader, logw io.Writer) {
	limited := &io.LimitedReader{R: stdout, N: maxHandshakeLine}
	br := bufio.NewReader(limited)
	line, err := br.ReadBytes('\n')
	if err != nil && limited.N <= 0 {
		// The cap was hit before a newline was found: refuse to buffer any
		// further rather than reading an unbounded amount from the module.
		h.hs <- HandshakeResult{Err: fmt.Errorf("handshake line too long (exceeds %d bytes)", maxHandshakeLine)}
		return
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 && err != nil {
		h.hs <- HandshakeResult{Err: err}
		return
	}
	h.hs <- HandshakeResult{Line: trimmed}
	fmt.Fprintf(logw, "%s\n", trimmed)
	_, _ = io.Copy(logw, br)
}

// Stop signals the whole process group: SIGTERM, then SIGKILL after grace.
func (h *execHandle) Stop(grace time.Duration) error {
	if h.pid <= 0 {
		return nil
	}
	tidy.Log(nil, "terminate module process group", syscall.Kill(-h.pid, syscall.SIGTERM), "pid", h.pid)
	select {
	case <-h.done:
		return nil
	case <-time.After(grace):
		return syscall.Kill(-h.pid, syscall.SIGKILL)
	}
}

// syncWriter guards a shared io.Writer with a mutex.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

const (
	defaultHandshakeTimeout = 5 * time.Second
	defaultHealthInterval   = 5 * time.Second
	defaultStopGrace        = modproto.StopGrace
	healthFailThreshold     = 3
	// defaultMinUptime is how long a life must serve before its end resets
	// the restart backoff.
	defaultMinUptime = 30 * time.Second
)

// backoff is capped exponential: 500ms, 1s, 2s, 4s, ... capped at 30s.
func backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	d := 500 * time.Millisecond << (attempt - 1)
	if d > 30*time.Second || d <= 0 {
		return 30 * time.Second
	}
	return d
}

// SupervisorConfig is the fully-injected configuration for one module's
// supervisor. Clock/After/Runner/Client are seams so tests are deterministic.
type SupervisorConfig struct {
	Name     string
	Manifest Manifest
	Spec     SpawnSpec
	Runner   Runner
	Client   *Client
	OnState  func(state string, health map[string]any)
	onSpawn  func(done <-chan struct{}) // Stop may signal without confirming exit
	Clock    func() time.Time
	After    func(time.Duration) <-chan time.Time
	Log      *slog.Logger

	// LogWriter captures the module's stdout tail + stderr (default io.Discard).
	LogWriter io.Writer

	// MintToken/RevokeToken manage the per-life module token.
	// When MintToken is set, the supervisor mints a fresh token at the start of
	// every life, injects it as TARIBOY_MODULE_TOKEN, and revokes it on EVERY
	// exit path (spawn fail, handshake reject/timeout, exit, unhealthy, cancel).
	MintToken   func() (string, error)
	RevokeToken func(token string)

	HandshakeTimeout time.Duration
	HealthInterval   time.Duration
	StopGrace        time.Duration

	// StopReason gives the reason sent with the module.stop hook when the
	// life is cancelled; nil or "" means modproto.StopReasonStop.
	StopReason func() string
	// OnRunning is told that a life serves (true, after the first health
	// check passed and the state is "running") and that a served life ends
	// (false, before the process is signalled; also after a crash). An error
	// on true refuses the life: the state becomes "error" with the message,
	// the process is stopped and the supervisor does not restart it.
	OnRunning func(running bool) error
	// HookTimeout bounds the module.stop hook (default modproto.HookTimeout).
	HookTimeout time.Duration
	// MinUptime is how long a life must stay "running" before its end resets
	// the restart backoff (default defaultMinUptime).
	MinUptime time.Duration
}

// Supervisor is a per-module state machine. It owns no store/bus state; it
// reports state changes through OnState (the host turns those into a store
// update + a system:modules bus event).
type Supervisor struct {
	cfg SupervisorConfig
	// runningAt is when the current life reached "running". Only the Run
	// goroutine touches it.
	runningAt time.Time
}

func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.After == nil {
		cfg.After = time.After
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.LogWriter == nil {
		cfg.LogWriter = io.Discard
	}
	if cfg.HandshakeTimeout <= 0 {
		cfg.HandshakeTimeout = defaultHandshakeTimeout
	}
	if cfg.HealthInterval <= 0 {
		cfg.HealthInterval = defaultHealthInterval
	}
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = defaultStopGrace
	}
	if cfg.HookTimeout <= 0 {
		cfg.HookTimeout = modproto.HookTimeout
	}
	if cfg.MinUptime <= 0 {
		cfg.MinUptime = defaultMinUptime
	}
	return &Supervisor{cfg: cfg}
}

func (s *Supervisor) state(state string, detail string) {
	if s.cfg.OnState != nil {
		s.cfg.OnState(state, map[string]any{
			"checked_at": store.FormatTime(s.cfg.Clock()),
			"detail":     detail,
		})
	}
}

// Run supervises the module until ctx is cancelled. On every return path it has
// graceful-stopped the process and reported "stopped".
func (s *Supervisor) Run(ctx context.Context) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			s.state("stopped", "daemon shutdown")
			return
		}
		reason, reachedRunning := s.oneLife(ctx)
		if reason == lifeCancelled {
			s.state("stopped", "daemon shutdown")
			return
		}
		if reason == lifeRefused {
			// The daemon refused to serve the module (its "error" state says
			// why). Restarting would only be refused again.
			return
		}
		if reachedRunning && s.cfg.Clock().Sub(s.runningAt) >= s.cfg.MinUptime {
			// The life served for at least MinUptime, so it wasn't a crash
			// loop. Reset the backoff counter so the NEXT restart starts from
			// the floor instead of carrying a near-cap delay from earlier,
			// unrelated failures. A shorter healthy life (a module whose
			// socket answers /health before its start fails) keeps growing
			// the delay.
			attempt = 0
		}
		attempt++
		s.cfg.Log.Warn("module restarting", "module", s.cfg.Name, "reason", reason, "attempt", attempt)
		select {
		case <-ctx.Done():
			s.state("stopped", "daemon shutdown")
			return
		case <-s.cfg.After(backoff(attempt)):
		}
	}
}

type lifeReason string

const (
	lifeCancelled lifeReason = "cancelled"
	lifeExited    lifeReason = "exited"
	lifeUnhealthy lifeReason = "unhealthy"
	lifeRejected  lifeReason = "rejected"
	// lifeRefused is a life OnRunning refused: it is not restarted.
	lifeRefused lifeReason = "refused"
)

// oneLife runs a single spawn→handshake→health cycle and returns why it
// ended, plus whether the life ever reached the "running" state (handshake
// ok + first health check passed). Run uses reachedRunning and runningAt to
// reset the backoff counter: a life that served for MinUptime before failing
// again is not part of a crash loop.
func (s *Supervisor) oneLife(ctx context.Context) (reason lifeReason, reachedRunning bool) {
	spec := s.cfg.Spec

	// Carry-forward 5: mint a fresh per-life token and guarantee revoke on EVERY
	// exit path below (defer runs whether we reject, exit, go unhealthy or cancel).
	if s.cfg.MintToken != nil {
		tok, err := s.cfg.MintToken()
		if err != nil {
			s.state("unhealthy", "token mint failed: "+err.Error())
			return lifeExited, reachedRunning
		}
		if s.cfg.RevokeToken != nil {
			defer s.cfg.RevokeToken(tok)
		}
		env := append([]string(nil), spec.Env...)
		env = append(env, modproto.ModuleTokenEnv+"="+tok)
		spec.Env = env
	}

	h, err := s.cfg.Runner.Start(spec, s.cfg.LogWriter)
	if err != nil {
		s.state("unhealthy", "spawn failed: "+err.Error())
		return lifeExited, reachedRunning
	}
	if s.cfg.onSpawn != nil {
		s.cfg.onSpawn(h.Done())
	}
	// Graceful process-group stop on every exit path, after the daemon stopped
	// routing to the module and asked it to stop. Carry-forward 2: on a
	// handshake timeout this is what unblocks the blocked ReadHandshake reader
	// (killing the group closes the module's stdout).
	activated := false
	defer func() { s.endLife(h, reason, reachedRunning, activated) }()

	if why, ok := s.awaitHandshake(ctx, h); !ok {
		return why, false
	}

	// Confirm the socket is listenable before declaring the module up.
	if err := s.probe(ctx); err != nil {
		s.state("unhealthy", "initial health: "+err.Error())
		return lifeExited, false
	}
	s.state("running", "")
	reachedRunning = true
	s.runningAt = s.cfg.Clock()
	if s.cfg.OnRunning != nil {
		if err := s.cfg.OnRunning(true); err != nil {
			s.cfg.Log.Warn("module refused", "module", s.cfg.Name, "err", err)
			s.state("error", "activation: "+err.Error())
			return lifeRefused, true
		}
		activated = true
	}
	return s.watch(ctx, h), true
}

// awaitHandshake waits for the module's handshake within the timeout and
// checks it. It reports false, with the reason the life ends, when the
// handshake fails or ctx ends first.
func (s *Supervisor) awaitHandshake(ctx context.Context, h ProcHandle) (lifeReason, bool) {
	select {
	case <-ctx.Done():
		return lifeCancelled, false
	case hr := <-h.Handshake():
		if hr.Err != nil {
			s.state("unhealthy", "handshake read: "+hr.Err.Error())
			return lifeRejected, false
		}
		hs, err := ReadHandshake(bytes.NewReader(append(hr.Line, '\n')))
		if err != nil {
			s.state("unhealthy", "handshake parse: "+err.Error())
			return lifeRejected, false
		}
		if err := hs.Validate(s.cfg.Manifest); err != nil {
			s.state("unhealthy", "handshake invalid: "+err.Error())
			return lifeRejected, false
		}
		// Carry-forward 4: the daemon owns the socket. Never trust the socket
		// the module echoes; the Client always dials the daemon-assigned path.
		if hs.Socket != "" && hs.Socket != s.cfg.Spec.Socket {
			s.cfg.Log.Warn("module announced a different socket; ignoring it",
				"module", s.cfg.Name, "announced", hs.Socket, "assigned", s.cfg.Spec.Socket)
		}
		// Carry-forward 3: the installed manifest's types are authoritative for
		// supervision/capability decisions. A mismatched handshake is a warning,
		// never a capability source and (here) never a rejection.
		if !sameTypeSet(hs.Types, s.cfg.Manifest.Types) {
			s.cfg.Log.Warn("module handshake types differ from manifest; using manifest",
				"module", s.cfg.Name, "announced", hs.Types, "manifest", s.cfg.Manifest.Types)
		}
		return "", true
	case <-s.cfg.After(s.cfg.HandshakeTimeout):
		s.state("unhealthy", "handshake timeout")
		return lifeRejected, false
	}
}

// watch runs the health loop of a running life and returns why it ended.
func (s *Supervisor) watch(ctx context.Context, h ProcHandle) lifeReason {
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return lifeCancelled
		case <-h.Done():
			s.state("unhealthy", "process exited")
			return lifeExited
		case <-s.cfg.After(s.cfg.HealthInterval):
			if err := s.probe(ctx); err != nil {
				fails++
				if fails >= healthFailThreshold {
					s.state("unhealthy", "health failed x"+fmt.Sprint(fails))
					return lifeUnhealthy
				}
			} else {
				fails = 0
			}
		}
	}
}

// endLife stops a life's process. A served life is first withdrawn
// (OnRunning(false)); a module that declares module.stop is then asked to stop
// with the reason, waiting at most HookTimeout, unless its process already
// exited. A hook error or timeout is logged and the stop proceeds.
func (s *Supervisor) endLife(h ProcHandle, reason lifeReason, served, activated bool) {
	if activated {
		if err := s.cfg.OnRunning(false); err != nil {
			s.cfg.Log.Warn("module withdraw failed", "module", s.cfg.Name, "err", err)
		}
	}
	if served && reason != lifeExited && s.cfg.Manifest.HasHook(modproto.HookModuleStop) {
		why := s.stopReason(reason)
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.HookTimeout)
		err := s.cfg.Client.Hook(ctx, modproto.HookModuleStop, modproto.StopRequest{Reason: why}, nil)
		cancel()
		if err != nil {
			s.cfg.Log.Warn("module.stop hook failed; stopping by signal", "module", s.cfg.Name, "reason", why, "err", err)
		}
	}
	tidy.Log(s.cfg.Log, "module process stop failed", h.Stop(s.cfg.StopGrace), "module", s.cfg.Name)
}

// stopReason is the module.stop reason of a life that ended for reason: a
// health restart hands over, a refused life stops, and a cancelled life takes
// the reason of whoever cancelled it.
func (s *Supervisor) stopReason(reason lifeReason) string {
	switch reason {
	case lifeUnhealthy:
		return modproto.StopReasonHandoff
	case lifeRefused:
		return modproto.StopReasonStop
	}
	if s.cfg.StopReason != nil {
		if why := s.cfg.StopReason(); why != "" {
			return why
		}
	}
	return modproto.StopReasonStop
}

func (s *Supervisor) probe(ctx context.Context) error {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return s.cfg.Client.Health(pctx)
}

// sameTypeSet reports whether a and b contain the same set of types (order and
// duplicates ignored).
func sameTypeSet(a, b []string) bool {
	set := make(map[string]bool, len(a))
	for _, t := range a {
		set[t] = true
	}
	other := make(map[string]bool, len(b))
	for _, t := range b {
		other[t] = true
	}
	if len(set) != len(other) {
		return false
	}
	for t := range set {
		if !other[t] {
			return false
		}
	}
	return true
}
