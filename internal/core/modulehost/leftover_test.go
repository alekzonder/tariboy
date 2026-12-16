package modulehost

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// syncBuffer is a log sink the host and the test may use at once.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startLeftover runs the fake module on sock as a process the test does not
// parent: a shell starts it in the background with working directory dir and
// exits, and the module starts its own session, like a module process that
// survived its daemon. It returns the module's pid.
func startLeftover(t *testing.T, sock, dir, logPath string, env ...string) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", `"$0" </dev/null >/dev/null 2>&1 &`, exe)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TARIBOY_FAKE_MODULE=module", "TARIBOY_MODULE_NAME=mod",
		"TARIBOY_MODULE_SOCKET="+sock, fakeModuleLogEnv+"="+logPath, fakeModuleSetsidEnv+"=1")
	cmd.Env = append(cmd.Env, env...)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	waitLog(t, logPath, "start")
	var pid int
	for _, e := range readModuleLog(t, logPath) {
		if rest, ok := strings.CutPrefix(e, "start_"); ok {
			pid, _ = strconv.Atoi(rest)
		}
	}
	if pid <= 1 {
		t.Fatalf("no leftover pid in %v", readModuleLog(t, logPath))
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL); _ = syscall.Kill(pid, syscall.SIGKILL) })
	// The listener must be what the host will see: a process of its own session.
	if !testutil.WaitFor(5*time.Second, func() bool { pgid, err := syscall.Getpgid(pid); return err == nil && pgid == pid }) {
		t.Fatal("leftover did not start its own session")
	}
	return pid
}

// stoppedModule installs the module, lets it run, then stops it, so the next
// Start begins a new life of an installed module.
func stoppedModule(t *testing.T, h *Host, logPath string, env ...string) Record {
	t.Helper()
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, []string{modproto.HookModuleStop}, env...)); err != nil {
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
	return recordOf(t, h)
}

func recordOf(t *testing.T, h *Host) Record {
	t.Helper()
	rec, ok, err := h.cfg.Store.Get("mod")
	if err != nil || !ok {
		t.Fatalf("record: ok=%v err=%v", ok, err)
	}
	return rec
}

func waitGone(t *testing.T, pid int, within time.Duration, what string) {
	t.Helper()
	if !testutil.WaitFor(within, func() bool { return gone(pid) }) {
		t.Fatalf("%s (pid %d) still running", what, pid)
	}
}

// A process of an earlier daemon life whose working directory is inside the
// module directory and that still listens on the module's socket is stopped
// before the new life starts.
func TestStartStopsLeftoverOnSocket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	h := moduleHost(t, nil)
	rec := stoppedModule(t, h, logPath)

	leftoverLog := filepath.Join(dir, "leftover.log")
	pid := startLeftover(t, h.SocketPath("mod"), h.workdir("mod"), leftoverLog)
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid, 10*time.Second, "leftover")
	if !slices.Contains(readModuleLog(t, leftoverLog), "signal_TERM") {
		t.Fatalf("leftover records = %v, want SIGTERM", readModuleLog(t, leftoverLog))
	}
	waitModuleState(t, h, "mod", "running")
	if n := startCount(t, logPath); n != 2 {
		t.Fatalf("host lives started = %d, want 2", n)
	}
}

// A verified leftover that ignores SIGTERM is killed after the stop grace.
func TestStartKillsLeftoverIgnoringTerm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	h := moduleHost(t, nil)
	rec := stoppedModule(t, h, logPath)

	pid := startLeftover(t, h.SocketPath("mod"), h.workdir("mod"), filepath.Join(dir, "leftover.log"), fakeModuleIgnoreTermEnv+"=1")
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid, defaultStopGrace+5*time.Second, "leftover ignoring SIGTERM")
	waitModuleState(t, h, "mod", "running")
}

// A listener on the module's socket whose executable and working directory
// are outside the module directory is not signalled: the host logs why and
// starts the new life as before.
func TestStartLeavesForeignListenerAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	logs := &syncBuffer{}
	h := moduleHost(t, func(c *HostConfig) { c.Log = slog.New(slog.NewTextHandler(logs, nil)) })
	rec := stoppedModule(t, h, logPath)

	foreignLog := filepath.Join(dir, "foreign.log")
	pid := startLeftover(t, h.SocketPath("mod"), t.TempDir(), foreignLog)
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	if gone(pid) {
		t.Fatal("a foreign listener was stopped")
	}
	if slices.Contains(readModuleLog(t, foreignLog), "signal_TERM") {
		t.Fatal("a foreign listener got SIGTERM")
	}
	out := logs.String()
	if !strings.Contains(out, "not provably the module's") || !strings.Contains(out, "pid="+strconv.Itoa(pid)) ||
		!strings.Contains(out, "outside") {
		t.Fatalf("no warning naming the pid and the mismatch in:\n%s", out)
	}
}

// Stop then Start during a slow module.stop: the start waits for the host's
// own stopping life, whose hook finishes with its reason before SIGTERM.
func TestStopThenStartLetsStopHookFinish(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	h := moduleHost(t, nil)
	if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, []string{modproto.HookModuleStop},
		fakeModuleSlowEnv+"="+modproto.HookModuleStop)); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	rec := recordOf(t, h)
	if err := h.Stop("mod"); err != nil {
		t.Fatal(err)
	}
	waitLog(t, logPath, "hook_module.stop") // the old life is inside its hook now
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	waitModuleState(t, h, "mod", "running")
	got := readModuleLog(t, logPath)
	hook := slices.Index(got, "hook_module.stop_stop")
	done := slices.Index(got, "hook_done_module.stop")
	term := slices.Index(got, "signal_TERM")
	if hook < 0 || done < hook || term < done {
		t.Fatalf("records = %v, want the stop hook with reason stop to finish before SIGTERM", got)
	}
	if n := startCount(t, logPath); n != 2 {
		t.Fatalf("lives started = %d, want 2", n)
	}
	if starts := slices.IndexFunc(got[term:], func(e string) bool { return strings.HasPrefix(e, "start_") }); starts < 0 {
		t.Fatalf("records = %v, want the new life to start after the old one ended", got)
	}
}

// The verification refuses init, the daemon and the daemon's own children,
// whatever their directories.
func TestVerifyLeftoverRefusesSelfInitAndChildren(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, pid := range []int{0, 1, os.Getpid()} {
		if err := verifyLeftover(pid, dir); err == nil {
			t.Errorf("verifyLeftover(%d) = nil", pid)
		}
	}
	child := exec.Command("sleep", "30")
	child.Dir = dir
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if err := verifyLeftover(child.Process.Pid, dir); err == nil || !strings.Contains(err.Error(), "started by this daemon") {
		t.Fatalf("verifyLeftover(own child) = %v", err)
	}
}

// within accepts the directory and paths under it, after resolving symlinks,
// and refuses a sibling sharing the prefix and relative paths.
func TestWithinModuleDir(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "mod")
	other := filepath.Join(root, "mod-other")
	for _, d := range []string{filepath.Join(dir, "work"), other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(dir, "work"), link); err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{
		dir: true, filepath.Join(dir, "work"): true, link: true,
		other: false, filepath.Join(other, "x"): false, "mod/work": false, "": false, root: false,
	}
	for path, want := range cases {
		if got := within(path, dir); got != want {
			t.Errorf("within(%q) = %v, want %v", path, got, want)
		}
	}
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

// A verified leftover whose leader exits on SIGTERM while another member of
// its group ignores SIGTERM: the member is killed through the group id.
func TestStartKillsLeftoverGroupMemberAfterLeaderExits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	logPath := filepath.Join(dir, "module.log")
	h := moduleHost(t, nil)
	rec := stoppedModule(t, h, logPath)

	leftoverLog := filepath.Join(dir, "leftover.log")
	leader := startLeftover(t, h.SocketPath("mod"), h.workdir("mod"), leftoverLog, fakeModuleChildEnv+"=1")
	var child int
	for _, e := range readModuleLog(t, leftoverLog) {
		if rest, ok := strings.CutPrefix(e, "child_"); ok {
			child, _ = strconv.Atoi(rest)
		}
	}
	if child <= 1 {
		t.Fatalf("no group member in %v", readModuleLog(t, leftoverLog))
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if pgid, err := syscall.Getpgid(child); err != nil || pgid != leader {
		t.Fatalf("member pgid = %d, %v; want the leader %d", pgid, err, leader)
	}
	if err := h.Start(rec); err != nil {
		t.Fatal(err)
	}
	waitGone(t, leader, 5*time.Second, "leader")
	waitGone(t, child, defaultStopGrace+5*time.Second, "group member ignoring SIGTERM")
	waitModuleState(t, h, "mod", "running")
}

// The draining entry of a life goes away when the life ends, also when no
// later Start of the name comes (Stop, Disable, Remove).
func TestDrainingClearedWhenLifeEnds(t *testing.T) {
	t.Parallel()
	draining := func(h *Host) int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.draining)
	}
	for _, how := range []string{"stop", "disable", "remove"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			logPath := filepath.Join(t.TempDir(), "module.log")
			h := moduleHost(t, nil)
			if _, err := installCoreModule(h, fakeModuleSource(t, "mod", "1.0.0", logPath, nil)); err != nil {
				t.Fatal(err)
			}
			waitModuleState(t, h, "mod", "running")
			var err error
			switch how {
			case "stop":
				err = h.Stop("mod")
			case "disable":
				_, err = h.Disable("mod")
			case "remove":
				err = h.Remove("mod")
			}
			if err != nil {
				t.Fatal(err)
			}
			if !testutil.WaitFor(15*time.Second, func() bool { return draining(h) == 0 }) {
				t.Fatalf("draining entries left after %s: %d", how, draining(h))
			}
		})
	}
}
