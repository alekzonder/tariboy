package daemonctl

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TestMain lets the test binary double as a fake tariboyd: when
// DAEMONCTL_FAKE_DAEMON is set (which EnsureUp's child inherits from the parent
// env), it binds the socket and writes its pidfile like a real daemon instead of
// running the test suite. This gives Restart a bin that actually "comes up"
// without depending on any external tool.
func TestMain(m *testing.M) {
	if os.Getenv("DAEMONCTL_FAKE_DAEMON") != "" {
		runFakeDaemon()
		return
	}
	// EnsureUp's children inherit this environment; keep live TARIBOY_*
	// variables and HOME out of them.
	cleanup, err := testutil.IsolateEnv()
	if err != nil {
		panic(err)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func runFakeDaemon() {
	if path := os.Getenv("DAEMONCTL_FAKE_ARGV_FILE"); path != "" {
		_ = os.WriteFile(path, []byte(strings.Join(os.Args[1:], "\n")), 0o600)
	}
	// When asked to, swallow SIGTERM so the process survives Down's graceful
	// signal and forces the SIGKILL-escalation path. Only SIGKILL then stops us.
	if os.Getenv("DAEMONCTL_FAKE_IGNORE_SIGTERM") != "" {
		signal.Notify(make(chan os.Signal, 1), syscall.SIGTERM)
	}
	if report := os.Getenv("DAEMONCTL_FAKE_MARKER_REPORT"); report != "" {
		terms := make(chan os.Signal, 1)
		signal.Notify(terms, syscall.SIGTERM)
		go func() {
			<-terms
			seen := "absent"
			if _, err := os.Stat(os.Getenv("DAEMONCTL_FAKE_MARKER")); err == nil {
				seen = "present"
			}
			_ = os.WriteFile(report, []byte(seen), 0o600)
			os.Exit(0)
		}()
	}
	sock := os.Getenv("DAEMONCTL_FAKE_SOCK")
	pidfile := os.Getenv("DAEMONCTL_FAKE_PIDFILE")
	if pidfile != "" {
		_ = os.WriteFile(pidfile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	}
	os.Remove(sock) // clear any stale socket left by a predecessor
	ln, err := net.Listen("unix", sock)
	if err != nil {
		os.Exit(1)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{"version":"fake","pid":1}}`)
	})}
	srv.Serve(ln) // blocks until SIGTERM terminates the process
}

// reap waits on a fake daemon pid in the background. EnsureUp detaches its child
// (Release, no Wait), so a killed fake would otherwise linger as an unreaped
// zombie whose pid still answers kill(pid,0). Reaping lets Down see ESRCH
// promptly and keeps the process table clean.
func reap(pid int) {
	go func() {
		var ws syscall.WaitStatus
		_, _ = syscall.Wait4(pid, &ws, 0, nil)
	}()
}

// startFakeDaemonEnv points cfg.DaemonBin at this test binary and sets the env
// the child inherits so it runs runFakeDaemon against cfg's socket/pidfile.
// Tests that call it stay sequential: t.Setenv changes the process env that
// every EnsureUp child inherits.
func startFakeDaemonEnv(t *testing.T, cfg *Config) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DaemonBin = exe
	t.Setenv("DAEMONCTL_FAKE_DAEMON", "1")
	t.Setenv("DAEMONCTL_FAKE_SOCK", cfg.Socket)
	t.Setenv("DAEMONCTL_FAKE_PIDFILE", cfg.PidFile)
}

func cfgIn(dir string) Config {
	return Config{
		RuntimeDir:   dir,
		Socket:       filepath.Join(dir, "tariboyd.sock"),
		PidFile:      filepath.Join(dir, "tariboyd.pid"),
		LogFile:      filepath.Join(dir, "tariboyd.log"),
		ReadyTimeout: 1500 * time.Millisecond,
		StopTimeout:  1500 * time.Millisecond,
		PollInterval: 50 * time.Millisecond,
	}
}

func TestResolveConfigAcceptsExplicitLoopbackHTTPAddr(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := ResolveConfig(func(key string) string {
		switch key {
		case "HOME", "TARIBOY_RUNTIME_DIR":
			return dir
		case "TARIBOY_HTTP_ADDR":
			return "127.0.0.1:18444"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != "127.0.0.1:18444" {
		t.Fatalf("HTTPAddr=%q", cfg.HTTPAddr)
	}
}

// The stop deadline covers a module's whole stop (module.stop hook, SIGTERM
// grace) plus a margin; the ready timeout stays as it was.
func TestResolveConfigStopTimeoutCoversModuleStop(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg, err := ResolveConfig(func(key string) string {
		if key == "HOME" || key == "TARIBOY_RUNTIME_DIR" {
			return dir
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StopTimeout != StopTimeout || StopTimeout < modproto.HookTimeout+modproto.StopGrace+time.Second {
		t.Fatalf("StopTimeout = %v (default %v), want at least hook timeout + stop grace + margin", cfg.StopTimeout, StopTimeout)
	}
	if cfg.ReadyTimeout != 5*time.Second {
		t.Fatalf("ReadyTimeout = %v, want 5s", cfg.ReadyTimeout)
	}
}

// Down waits the stop timeout, not the ready timeout, before SIGKILL: a
// daemon that takes longer than the ready timeout to stop exits on its own.
func TestDownWaitsStopTimeoutBeforeKill(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := cfgIn(dir)
	cfg.ReadyTimeout = 100 * time.Millisecond
	cfg.StopTimeout = 5 * time.Second
	child := exec.Command("sh", "-c", `trap 'sleep 1; exit 0' TERM; while :; do sleep 0.1; done`)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	if err := os.WriteFile(cfg.PidFile, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	state := make(chan *os.ProcessState, 1)
	go func() { _ = child.Wait(); state <- child.ProcessState }()
	time.Sleep(200 * time.Millisecond) // let sh install its trap
	if err := Down(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Down err = %v", err)
	}
	select {
	case st := <-state:
		if ws, ok := st.Sys().(syscall.WaitStatus); !ok || ws.Signaled() || ws.ExitStatus() != 0 {
			t.Fatalf("daemon ended with %v, want a clean exit before SIGKILL", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("process not reaped after Down")
	}
}

// A Config without a stop timeout uses the default rather than killing at once.
func TestDownZeroStopTimeoutUsesDefault(t *testing.T) {
	t.Parallel()
	if got := (Config{}).stopTimeout(); got != StopTimeout {
		t.Fatalf("stopTimeout() = %v, want %v", got, StopTimeout)
	}
}

func TestEnsureUpForwardsExplicitHTTPAddrAsLiteralArgv(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgIn(dir)
	cfg.HTTPAddr = "127.0.0.1:18444"
	startFakeDaemonEnv(t, &cfg)
	argvFile := filepath.Join(dir, "argv")
	t.Setenv("DAEMONCTL_FAKE_ARGV_FILE", argvFile)

	started, err := EnsureUp(context.Background(), cfg, io.Discard)
	if err != nil || !started {
		t.Fatalf("EnsureUp started=%v err=%v", started, err)
	}
	if pid, ok := readPid(cfg); ok {
		reap(pid)
	}
	defer Down(context.Background(), cfg, io.Discard)
	got, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "--http-addr\n127.0.0.1:18444" {
		t.Fatalf("argv=%q", got)
	}
}

// serveStatus binds a unix socket answering GET /api/daemon/status, mimicking a
// live daemon so EnsureUp/Status see it as up.
func serveStatus(t *testing.T, sock string) func() {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true,"result":{"version":"test","pid":1}}`)
	})}
	go srv.Serve(ln)
	return func() { srv.Close() }
}

func TestEnsureUpNoopWhenAlreadyRunning(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := cfgIn(dir)
	stop := serveStatus(t, cfg.Socket)
	defer stop()

	started, err := EnsureUp(context.Background(), cfg, io.Discard)
	if err != nil {
		t.Fatalf("EnsureUp err = %v", err)
	}
	if started {
		t.Fatal("started = true, want false (already running)")
	}
}

// A large daemon log from the previous run moves to tariboyd.log.1 before the
// new daemon starts writing.
// Sequential, like TestEnsureUpTimeoutSurfacesLog: the fake daemon script is
// written and run at once, and a parallel test's fork can hold it open for
// writing (ETXTBSY).
func TestEnsureUpRotatesLargeLog(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgIn(dir)
	// Rotation happens before the start; the failing fake need not be awaited.
	cfg.ReadyTimeout = 100 * time.Millisecond
	if err := os.WriteFile(cfg.LogFile, []byte("OLD RUN OUTPUT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(cfg.LogFile, LogMaxBytes+1); err != nil { // sparse
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "fakedaemon.sh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho NEW >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.DaemonBin = bin
	_, _ = EnsureUp(context.Background(), cfg, io.Discard)
	if b, _ := os.ReadFile(cfg.LogFile + ".1"); !strings.HasPrefix(string(b), "OLD RUN OUTPUT\n") {
		t.Fatalf("rotated log starts with %q", b[:min(len(b), 20)])
	}
	if b, _ := os.ReadFile(cfg.LogFile); strings.Contains(string(b), "OLD") {
		t.Fatalf("current log still has the old run: %q", b)
	}
}

func TestEnsureUpTimeoutSurfacesLog(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgIn(dir)
	// The fake exits at once; the timeout only has to outlast its log write.
	cfg.ReadyTimeout = 500 * time.Millisecond
	bin := filepath.Join(dir, "fakedaemon.sh")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho BOOT_FAILURE >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.DaemonBin = bin

	started, err := EnsureUp(context.Background(), cfg, io.Discard)
	if started || err == nil {
		t.Fatalf("EnsureUp started=%v err=%v, want started=false + error", started, err)
	}
	if !strings.Contains(err.Error(), "BOOT_FAILURE") {
		t.Fatalf("error should surface the log tail, got: %v", err)
	}
}

func TestDownTerminatesPidAndClearsPidfile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := cfgIn(dir)
	cfg.StopTimeout = 2 * time.Second
	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	if err := os.WriteFile(cfg.PidFile, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	go child.Wait() // reap when killed

	if err := Down(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Down err = %v", err)
	}
	// give the kernel a moment to finish reaping before probing liveness
	if !testutil.WaitFor(time.Second, func() bool { return syscall.Kill(pid, 0) != nil }) {
		t.Fatal("process still alive after Down")
	}
	if _, err := os.Stat(cfg.PidFile); !os.IsNotExist(err) {
		t.Fatalf("pidfile should be gone, stat err = %v", err)
	}
}

func TestRestartStartsWhenStopped(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgIn(dir)
	startFakeDaemonEnv(t, &cfg)

	if alive(cfg) {
		t.Fatal("precondition: daemon should be down before Restart")
	}
	if err := Restart(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Restart from stopped err = %v", err)
	}
	if pid, ok := readPid(cfg); ok {
		reap(pid)
	}
	defer Down(context.Background(), cfg, io.Discard) // clean up the started fake
	if !alive(cfg) {
		t.Fatal("daemon not up after Restart from a stopped state")
	}
}

func TestRestartStopsThenStarts(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgIn(dir)
	startFakeDaemonEnv(t, &cfg)

	// Bring up a first instance so Restart has a running daemon to stop.
	started, err := EnsureUp(context.Background(), cfg, io.Discard)
	if err != nil || !started {
		t.Fatalf("initial EnsureUp started=%v err=%v", started, err)
	}
	defer Down(context.Background(), cfg, io.Discard)
	pid1, ok := readPid(cfg)
	if !ok {
		t.Fatal("no pidfile after initial start")
	}
	reap(pid1) // let Down observe pid1 exit instead of a lingering zombie

	if err := Restart(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Restart err = %v", err)
	}
	if !alive(cfg) {
		t.Fatal("daemon not up after Restart")
	}
	pid2, ok := readPid(cfg)
	if !ok {
		t.Fatal("no pidfile after Restart")
	}
	reap(pid2)
	if pid2 == pid1 {
		t.Fatalf("Restart reused pid %d; expected the old instance to be stopped and a new one started", pid1)
	}
	// The original process should be gone (SIGTERM'd by Down).
	if !testutil.WaitFor(time.Second, func() bool { return syscall.Kill(pid1, 0) != nil }) {
		t.Fatalf("old daemon pid %d still alive after Restart", pid1)
	}
}

func TestWaitPidGone(t *testing.T) {
	t.Parallel()
	// A live process is not gone within the timeout.
	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	pid := child.Process.Pid
	go child.Wait() // reap on kill
	if waitPidGone(context.Background(), pid, 150*time.Millisecond, 20*time.Millisecond) {
		t.Fatal("waitPidGone reported a live process as gone")
	}
	// After it dies and is reaped, waitPidGone confirms it gone.
	_ = child.Process.Kill()
	if !waitPidGone(context.Background(), pid, 2*time.Second, 20*time.Millisecond) {
		t.Fatal("waitPidGone did not observe the killed process exit")
	}
	// A nonsensical pid is treated as already gone.
	if !waitPidGone(context.Background(), 0, time.Second, 20*time.Millisecond) {
		t.Fatal("waitPidGone(0) should report gone")
	}
}

// TestRestartRecoversAfterSigkillEscalation drives the escalation path: the fake
// daemon ignores SIGTERM, so Down times out and SIGKILLs it, then Restart must
// still bring up a fresh instance (new pid, old pid gone) rather than mistaking
// the dying daemon for a live one and skipping the start.
func TestRestartRecoversAfterSigkillEscalation(t *testing.T) {
	dir := t.TempDir()
	cfg := cfgIn(dir)
	cfg.StopTimeout = 600 * time.Millisecond // keep the SIGTERM timeout short
	startFakeDaemonEnv(t, &cfg)
	t.Setenv("DAEMONCTL_FAKE_IGNORE_SIGTERM", "1")

	started, err := EnsureUp(context.Background(), cfg, io.Discard)
	if err != nil || !started {
		t.Fatalf("initial EnsureUp started=%v err=%v", started, err)
	}
	defer Down(context.Background(), cfg, io.Discard)
	pid1, ok := readPid(cfg)
	if !ok {
		t.Fatal("no pidfile after initial start")
	}
	reap(pid1)

	if err := Restart(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Restart err = %v", err)
	}
	if !alive(cfg) {
		t.Fatal("daemon not up after Restart across a SIGKILL escalation")
	}
	pid2, ok := readPid(cfg)
	if !ok {
		t.Fatal("no pidfile after Restart")
	}
	reap(pid2)
	if pid2 == pid1 {
		t.Fatalf("Restart reused pid %d; expected a fresh instance", pid1)
	}
	if !waitPidGone(context.Background(), pid1, 2*time.Second, 20*time.Millisecond) {
		t.Fatalf("old daemon pid %d still alive after Restart", pid1)
	}
}

func TestGetStatusReflectsSocket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := cfgIn(dir)
	if s := GetStatus(cfg); s.Running {
		t.Fatal("status running=true with no socket")
	}
	stop := serveStatus(t, cfg.Socket)
	defer stop()
	if s := GetStatus(cfg); !s.Running {
		t.Fatal("status running=false with live socket")
	}
}

func TestTailLogReturnsLastLines(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := cfgIn(dir)
	if err := os.WriteFile(cfg.LogFile, []byte("a\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	if err := TailLog(context.Background(), cfg, 2, false, &sb); err != nil {
		t.Fatal(err)
	}
	if got := sb.String(); got != "c\nd\n" {
		t.Fatalf("tail = %q, want \"c\\nd\\n\"", got)
	}
}

// startMarkerReportingDaemon starts a fake daemon that, on SIGTERM, writes
// whether the handoff marker existed to the returned file and exits.
func startMarkerReportingDaemon(t *testing.T, cfg *Config) (report string) {
	t.Helper()
	startFakeDaemonEnv(t, cfg)
	report = filepath.Join(t.TempDir(), "marker-report")
	t.Setenv("DAEMONCTL_FAKE_MARKER_REPORT", report)
	t.Setenv("DAEMONCTL_FAKE_MARKER", paths.Paths{Runtime: cfg.RuntimeDir}.HandoffMarker())
	if started, err := EnsureUp(context.Background(), *cfg, io.Discard); err != nil || !started {
		t.Fatalf("EnsureUp started=%v err=%v", started, err)
	}
	pid, ok := readPid(*cfg)
	if !ok {
		t.Fatal("no pidfile after start")
	}
	reap(pid)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return report
}

func TestRestartWritesHandoffMarker(t *testing.T) {
	cfg := cfgIn(t.TempDir())
	report := startMarkerReportingDaemon(t, &cfg)
	if err := Restart(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Restart err = %v", err)
	}
	if pid, ok := readPid(cfg); ok {
		reap(pid)
		defer syscall.Kill(pid, syscall.SIGKILL)
	}
	if got, _ := os.ReadFile(report); string(got) != "present" {
		t.Fatalf("stopped daemon saw handoff marker %q, want present", got)
	}
}

func TestDownDoesNotWriteHandoffMarker(t *testing.T) {
	cfg := cfgIn(t.TempDir())
	report := startMarkerReportingDaemon(t, &cfg)
	if err := Down(context.Background(), cfg, io.Discard); err != nil {
		t.Fatalf("Down err = %v", err)
	}
	if got, _ := os.ReadFile(report); string(got) != "absent" {
		t.Fatalf("stopped daemon saw handoff marker %q, want absent", got)
	}
}

func TestRestartRemovesHandoffMarkerWhenDownFails(t *testing.T) {
	cfg := cfgIn(t.TempDir())
	startMarkerReportingDaemon(t, &cfg)
	// A live daemon without a pidfile makes Down refuse.
	if err := os.Remove(cfg.PidFile); err != nil {
		t.Fatal(err)
	}
	if err := Restart(context.Background(), cfg, io.Discard); err == nil {
		t.Fatal("Restart succeeded without a pidfile")
	}
	if _, err := os.Stat(paths.Paths{Runtime: cfg.RuntimeDir}.HandoffMarker()); !os.IsNotExist(err) {
		t.Fatalf("handoff marker after a failed stop: stat err = %v", err)
	}
}
