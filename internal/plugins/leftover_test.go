package plugins

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
)

// startLeftover runs the fake module outside the host on the socket of
// module name, like a process that survived the previous daemon. The
// returned channel closes once the process is reaped.
func startLeftover(t *testing.T, sock, logPath string, env ...string) (int, <-chan struct{}) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "TARIBOY_FAKE_PLUGIN=module", "TARIBOY_PLUGIN_NAME=mod",
		"TARIBOY_PLUGIN_SOCKET="+sock, fakeModuleLogEnv+"="+logPath)
	cmd.Env = append(cmd.Env, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { _ = cmd.Wait(); close(reaped) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	waitLog(t, logPath, "start")
	return cmd.Process.Pid, reaped
}

// stoppedModule installs the module, lets it run, then stops it, so the next
// Start begins a new life of an installed module.
func stoppedModule(t *testing.T, h *Host, logPath string) Record {
	t.Helper()
	if _, err := h.Install(fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	if err := h.Stop("mod"); err != nil {
		t.Fatal(err)
	}
	if !testutil.WaitFor(15*time.Second, func() bool { _, ok := h.RunningSocket("mod"); return !ok }) {
		t.Fatal("module still running after Stop")
	}
	waitLog(t, logPath, "signal")
	rec, ok, err := h.cfg.Store.Get("mod")
	if err != nil || !ok {
		t.Fatalf("record: ok=%v err=%v", ok, err)
	}
	return rec
}

// A process from an earlier daemon life that still listens on the module's
// socket is stopped before the new life starts, so the two never run side by
// side.
func TestStartStopsLeftoverOnSocket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	h := moduleHost(t, nil)
	rec := stoppedModule(t, h, logPath)

	leftoverLog := filepath.Join(dir, "leftover.log")
	_, reaped := startLeftover(t, h.SocketPath("mod"), leftoverLog)
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reaped:
	case <-time.After(10 * time.Second):
		t.Fatal("leftover process still running after Start")
	}
	if !slices.Contains(readModuleLog(t, leftoverLog), "signal_TERM") {
		t.Fatalf("leftover records = %v, want SIGTERM", readModuleLog(t, leftoverLog))
	}
	waitModuleState(t, h, "mod", "running")
	if n := startCount(t, logPath); n != 2 {
		t.Fatalf("host lives started = %d, want 2", n)
	}
}

// A leftover that ignores SIGTERM is killed after the stop grace.
func TestStartKillsLeftoverIgnoringTerm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	h := moduleHost(t, nil)
	rec := stoppedModule(t, h, logPath)

	_, reaped := startLeftover(t, h.SocketPath("mod"), filepath.Join(dir, "leftover.log"), fakeModuleIgnoreTermEnv+"=1")
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reaped:
	case <-time.After(defaultStopGrace + 5*time.Second):
		t.Fatal("leftover ignoring SIGTERM still running after Start")
	}
	waitModuleState(t, h, "mod", "running")
}

// A socket file nobody listens on (the earlier process is gone) does not hold
// the start up.
func TestSocketHolderIgnoresDeadSocket(t *testing.T) {
	t.Parallel()
	sock := filepath.Join(testutil.ShortDir(t), "dead.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if pid, ok := socketHolder(sock); ok {
		t.Fatalf("socketHolder = %d on a dead socket", pid)
	}
	if pid, ok := socketHolder(filepath.Join(filepath.Dir(sock), "missing.sock")); ok {
		t.Fatalf("socketHolder = %d on a missing socket", pid)
	}
}
