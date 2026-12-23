package shim

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"
)

// Tests in this package stay sequential when they swap package hooks
// (the tmux supervisor hooks, serverConnTimeoutNanos), call
// t.Setenv or change TERM, or send SIGHUP to the test process, which every
// in-process RunTmuxSupervisor would receive.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == TmuxSupervisorMode || os.Args[1] == "session") {
		if err := Main(os.Args[1:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "shim-")
	if err != nil {
		panic(err)
	}
	for _, k := range []string{"HOME", "TARIBOY_BASE_DIR", "TARIBOY_RUNTIME_DIR", "TMUX_TMPDIR"} {
		if err := os.Setenv(k, dir); err != nil {
			panic(err)
		}
	}
	os.Unsetenv("TMUX")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// waitForPIDFile waits for path to hold a pid above 1 and returns it, or 0
// when timeout passes first.
func waitForPIDFile(path string, timeout time.Duration) int {
	var pid int
	waitFor(timeout, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil && pid > 1
	})
	if pid <= 1 {
		return 0
	}
	return pid
}

func processGone(pid int) bool { return syscall.Kill(pid, 0) != nil }

// hasProcessState reads the child state from
// /proc/<pid>/stat on Linux and ps elsewhere.
func hasProcessState(pid int, state byte) bool {
	if data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// The state follows the parenthesised command name.
		if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) {
			return data[i+2] == state
		}
		return false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), string(state))
}

// A zero deadline means "no hard timeout" — the watchdog must never fire on its
// own, yet must still accept a later Set() (e.g. a resync that arms a real
// deadline). This is what lets an iteration with a hard timeout of 0 run until
// it exits or is stopped.
func TestDeadlineWatchdogZeroDeadlineNeverFiresButCanBeArmed(t *testing.T) {
	t.Parallel()
	// The watchdog is timer-only code; the bubble's fake clock runs it instantly.
	synctest.Test(t, func(t *testing.T) {
		fired := make(chan struct{}, 1)
		w := newDeadlineWatchdog(time.Time{}, func() { fired <- struct{}{} })
		defer w.Stop()
		select {
		case <-fired:
			t.Fatal("watchdog with a zero (disabled) deadline fired on its own")
		case <-time.After(time.Hour):
		}
		// A subsequent Set must still arm the watchdog.
		deadline := time.Now().Add(40 * time.Millisecond).UTC().Format(time.RFC3339Nano)
		if err := w.Set(deadline); err != nil {
			t.Fatal(err)
		}
		select {
		case <-fired:
		case <-time.After(250 * time.Millisecond):
			t.Fatal("watchdog did not fire after being armed via Set")
		}
	})
}

func TestDeadlineWatchdogResetHonorsLatestAbsoluteDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fired := make(chan struct{}, 1)
		w := newDeadlineWatchdog(time.Now().Add(40*time.Millisecond), func() { fired <- struct{}{} })
		defer w.Stop()
		deadline := time.Now().Add(150 * time.Millisecond).UTC().Format(time.RFC3339Nano)
		if err := w.Set(deadline); err != nil {
			t.Fatal(err)
		}
		select {
		case <-fired:
			t.Fatal("watchdog fired at stale deadline after reset")
		case <-time.After(80 * time.Millisecond):
		}
		select {
		case <-fired:
		case <-time.After(250 * time.Millisecond):
			t.Fatal("watchdog did not fire at updated deadline")
		}
	})
}

func TestNonTerminalStdinErrorIncludesDarwinENODEV(t *testing.T) {
	t.Parallel()
	if !isNonTerminalStdinError(unix.ENODEV) {
		t.Fatal("Darwin ENODEV was treated as a terminal inspection failure")
	}
	if isNonTerminalStdinError(unix.EPERM) {
		t.Fatal("unexpected terminal inspection error was ignored")
	}
}

func TestRunTmuxSupervisorPreservesExitAndArgv(t *testing.T) {
	binDir := t.TempDir()
	harness := filepath.Join(binDir, "harness with spaces")
	script := "#!/bin/sh\nprintf '%s\\000' \"$@\" > \"$SHIM_TEST_ARGV\"\nexit \"$SHIM_TEST_EXIT\"\n"
	if err := os.WriteFile(harness, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTmux := filepath.Join(binDir, "tmux")
	if err := os.WriteFile(fakeTmux, []byte("#!/bin/sh\n[ \"$1\" = list-sessions ] && printf 'supervised\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wantArgv := []string{"argument with spaces", "it's quoted", ""}

	for _, wantExit := range []int{0, 127} {
		t.Run(strconv.Itoa(wantExit), func(t *testing.T) {
			logsDir := t.TempDir()
			statusPath := filepath.Join(logsDir, "harness.exit-status")
			capturePath := filepath.Join(t.TempDir(), "argv")
			t.Setenv("SHIM_TEST_ARGV", capturePath)
			t.Setenv("SHIM_TEST_EXIT", strconv.Itoa(wantExit))
			t.Setenv("PATH", binDir)

			if err := RunTmuxSupervisor("supervised", statusPath, append([]string{harness}, wantArgv...)); err != nil {
				t.Fatal(err)
			}
			if gotArgv := readNULTerminatedArgs(t, capturePath); !reflect.DeepEqual(gotArgv, wantArgv) {
				t.Fatalf("harness argv = %#v, want %#v", gotArgv, wantArgv)
			}
			gotStatus, err := os.ReadFile(statusPath)
			if err != nil {
				t.Fatalf("read status: %v", err)
			}
			if want := strconv.Itoa(wantExit) + "\n"; string(gotStatus) != want {
				t.Fatalf("status = %q, want %q", gotStatus, want)
			}
			info, err := os.Stat(statusPath)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("status mode = %o, want 600", got)
			}
			temps, err := filepath.Glob(statusPath + ".tmp.*")
			if err != nil {
				t.Fatal(err)
			}
			if len(temps) != 0 {
				t.Fatalf("temporary status files remain after atomic rename: %#v", temps)
			}
		})
	}
}

// Sequential: it writes an executable and runs it at once; a parallel
// test's fork can still hold the file open for writing (ETXTBSY).
func TestRunTmuxSupervisorIgnoresStoppedHarness(t *testing.T) {
	dir := t.TempDir()
	harness := filepath.Join(dir, "stoppable-harness.sh")
	if err := os.WriteFile(harness, []byte(`#!/bin/sh
printf '%s\n' "$$" > "$1"
trap ':' TERM
while [ ! -e "$2" ]; do /bin/sleep 0.01; done
exit 23
`), 0o700); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(dir, "harness.pid")
	releasePath := filepath.Join(dir, "release")
	statusPath := filepath.Join(dir, "status")
	cmd := exec.Command(os.Args[0], TmuxSupervisorMode, "supervised", statusPath, "--", harness, pidPath, releasePath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()
	waited := false

	pid := waitForPIDFile(pidPath, 2*time.Second)
	if pid <= 1 {
		t.Fatal("harness did not write a valid pid")
	}
	t.Cleanup(func() {
		_ = os.WriteFile(releasePath, nil, 0o600)
		_ = syscall.Kill(pid, syscall.SIGCONT)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		if !waited {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Error("supervisor did not exit during cleanup")
			}
		}
	})

	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	// The supervisor's wait is notified once the harness is really stopped.
	if !waitFor(2*time.Second, func() bool { return hasProcessState(pid, 'T') }) {
		t.Fatal("harness did not stop after SIGSTOP")
	}
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil && !errors.Is(err, syscall.ESRCH) {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		waited = true
		t.Fatalf("supervisor treated stop/continue as exit: %v; status %d", err, readSupervisorStatus(t, statusPath))
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
		t.Fatalf("status written before exit: %v", err)
	}
	if err := os.WriteFile(releasePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := <-done
	waited = true
	if err != nil {
		t.Fatal(err)
	}
	if got := readSupervisorStatus(t, statusPath); got != 23 {
		t.Fatalf("status = %d, want 23", got)
	}
}

func readSupervisorStatus(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	status, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return status
}

func TestRunTmuxSupervisorOperationalFailuresDoNotWriteStatus(t *testing.T) {
	testErr := errors.New("test syscall failure")
	tests := []struct {
		name string
		wait func(int) error
		kill func(int, syscall.Signal) error
		reap func(int, *syscall.WaitStatus, int, *syscall.Rusage) (int, error)
	}{
		{
			name: "observer failure",
			wait: func(int) error { return testErr },
		},
		{
			name: "group signal failure",
			wait: func(int) error { return nil },
			kill: func(int, syscall.Signal) error { return testErr },
		},
		{
			name: "reap failure",
			wait: func(int) error { return nil },
			reap: func(int, *syscall.WaitStatus, int, *syscall.Rusage) (int, error) {
				return -1, testErr
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			oldWait, oldKill, oldReap := waitTmuxChildExit, killTmuxGroup, reapTmuxChild
			waitTmuxChildExit = tc.wait
			pid := 0
			killTmuxGroup = func(target int, signal syscall.Signal) error {
				pid = -target
				if tc.kill != nil {
					return tc.kill(target, signal)
				}
				return syscall.Kill(target, signal)
			}
			if tc.reap != nil {
				reapTmuxChild = tc.reap
			}
			statusPath := filepath.Join(t.TempDir(), "status")
			start := time.Now()
			err := RunTmuxSupervisor("supervised", statusPath, []string{"/bin/sh", "-c", "while :; do /bin/sleep 1; done"})
			waitTmuxChildExit, killTmuxGroup, reapTmuxChild = oldWait, oldKill, oldReap
			if pid > 1 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
				var status syscall.WaitStatus
				_, _ = syscall.Wait4(pid, &status, 0, nil)
			}
			if !errors.Is(err, testErr) {
				t.Fatalf("error = %v, want test syscall failure", err)
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Fatalf("operational failure returned after %v", elapsed)
			}
			if _, statErr := os.Stat(statusPath); !os.IsNotExist(statErr) {
				t.Fatalf("status written after operational failure: %v", statErr)
			}
		})
	}
}

func TestRunTmuxSupervisorHUPPreservesCooperativeExit(t *testing.T) {
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "harness.pid")
	statusPath := filepath.Join(dir, "status")
	harness := filepath.Join(dir, "cooperative-harness.sh")
	if err := os.WriteFile(harness, []byte(`#!/bin/sh
trap 'exit 23' TERM
printf '%s\n' "$$" > "$1"
while :; do /bin/sleep 1; done
`), 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- RunTmuxSupervisor("supervised", statusPath, []string{harness, pidPath}) }()
	if waitForPIDFile(pidPath, 2*time.Second) == 0 {
		t.Fatal("harness did not become ready")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cooperative harness did not exit after HUP")
	}
	if got := readSupervisorStatus(t, statusPath); got != 23 {
		t.Fatalf("status = %d, want 23", got)
	}
}

// shortenTmuxSupervisorWaits lowers the supervisor's TERM and KILL waits to
// wait for the rest of the test.
func shortenTmuxSupervisorWaits(t *testing.T, wait time.Duration) {
	t.Helper()
	oldTerm, oldKill := tmuxTermWait, tmuxKillWait
	tmuxTermWait, tmuxKillWait = wait, wait
	t.Cleanup(func() { tmuxTermWait, tmuxKillWait = oldTerm, oldKill })
}

func TestRunTmuxSupervisorBoundedExitWaits(t *testing.T) {
	const wait = 300 * time.Millisecond
	shortenTmuxSupervisorWaits(t, wait)
	t.Run("TERM wait expires before KILL observes exit", func(t *testing.T) {
		oldWait, oldKill := waitTmuxChildExit, killTmuxGroup
		killed := make(chan struct{})
		var once sync.Once
		waitTmuxChildExit = func(int) error {
			<-killed
			return nil
		}
		killTmuxGroup = func(pid int, signal syscall.Signal) error {
			err := syscall.Kill(pid, signal)
			if signal == syscall.SIGKILL {
				once.Do(func() { close(killed) })
			}
			return err
		}
		t.Cleanup(func() {
			waitTmuxChildExit, killTmuxGroup = oldWait, oldKill
		})

		dir := t.TempDir()
		pidPath := filepath.Join(dir, "harness.pid")
		statusPath := filepath.Join(dir, "status")
		done := make(chan error, 1)
		go func() {
			done <- RunTmuxSupervisor("supervised", statusPath, []string{"/bin/sh", "-c", `trap '' TERM; printf '%s' "$$" > "$1"; while :; do /bin/sleep 1; done`, "harness", pidPath})
		}()
		if waitForPIDFile(pidPath, 2*time.Second) == 0 {
			t.Fatal("harness did not become ready")
		}
		start := time.Now()
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < wait || elapsed > wait+time.Second {
			t.Fatalf("TERM wait elapsed %v, want %v expiry", elapsed, wait)
		}
		if got := readSupervisorStatus(t, statusPath); got != 137 {
			t.Fatalf("status = %d, want 137", got)
		}
	})

	t.Run("KILL wait expires without status", func(t *testing.T) {
		oldWait := waitTmuxChildExit
		release := make(chan struct{})
		entered := make(chan struct{})
		waitTmuxChildExit = func(int) error {
			close(entered)
			<-release
			return nil
		}
		t.Cleanup(func() {
			close(release)
			// The supervisor's observer goroutine reads the hook before it
			// blocks; restoring it is ordered after that read only once the
			// fake has been entered.
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
			}
			waitTmuxChildExit = oldWait
		})

		dir := t.TempDir()
		pidPath := filepath.Join(dir, "harness.pid")
		statusPath := filepath.Join(dir, "status")
		done := make(chan error, 1)
		go func() {
			done <- RunTmuxSupervisor("supervised", statusPath, []string{"/bin/sh", "-c", `trap '' TERM; printf '%s' "$$" > "$1"; while :; do /bin/sleep 1; done`, "harness", pidPath})
		}()
		pid := waitForPIDFile(pidPath, 2*time.Second)
		if pid <= 1 {
			t.Fatal("harness did not write a valid pid")
		}
		start := time.Now()
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		err := <-done
		if elapsed := time.Since(start); elapsed < 2*wait || elapsed > 2*wait+time.Second {
			t.Fatalf("bounded waits elapsed %v, want %v", elapsed, 2*wait)
		}
		if err == nil {
			t.Fatal("supervisor succeeded without confirmed child exit")
		}
		if _, statErr := os.Stat(statusPath); !os.IsNotExist(statErr) {
			t.Fatalf("status written after exit wait expiry: %v", statErr)
		}
		if pid > 1 {
			var status syscall.WaitStatus
			_, _ = syscall.Wait4(pid, &status, 0, nil)
		}
	})
}

// Sequential: it writes an executable and runs it at once; a parallel
// test's fork can still hold the file open for writing (ETXTBSY).
func TestRunTmuxSupervisorPreservesExitedHarnessStatusAndKillsDescendant(t *testing.T) {
	dir := t.TempDir()
	harness := filepath.Join(dir, "race-harness.sh")
	if err := os.WriteFile(harness, []byte(`#!/bin/sh
/bin/sh -c 'printf '\''%s\n'\'' "$$" > "$1"; trap '\'''\'' HUP INT TERM; /bin/sleep 0.3; printf survived > "$2"' child "$3" "$4" &
printf ready > "$1"
while [ ! -e "$2" ]; do /bin/sleep 0.01; done
exit 23
`), 0o700); err != nil {
		t.Fatal(err)
	}
	readyPath := filepath.Join(dir, "ready")
	releasePath := filepath.Join(dir, "release")
	childPIDPath := filepath.Join(dir, "child.pid")
	survivedPath := filepath.Join(dir, "survived")
	statusPath := filepath.Join(dir, "status")
	cmd := exec.Command(os.Args[0], TmuxSupervisorMode, "supervised", statusPath, "--", harness, readyPath, releasePath, childPIDPath, survivedPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waited := false
	t.Cleanup(func() {
		_ = os.WriteFile(releasePath, nil, 0o600)
		_ = cmd.Process.Signal(syscall.SIGCONT)
		if !waited {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Error("bounded supervisor did not exit during cleanup")
			}
		}
		if data, err := os.ReadFile(childPIDPath); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
				waitFor(time.Second, func() bool { return processGone(pid) })
			}
		}
	})

	if !waitFor(2*time.Second, func() bool {
		_, err := os.Stat(readyPath)
		return err == nil
	}) {
		t.Fatal("harness did not become ready")
	}
	childPID := waitForPIDFile(childPIDPath, 2*time.Second)
	if childPID <= 1 {
		t.Fatal("descendant did not write a valid pid")
	}
	if err := os.WriteFile(releasePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		waited = true
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not reap the exited harness")
	}
	data, err := os.ReadFile(statusPath)
	if err != nil || string(data) != "23\n" {
		t.Fatalf("status = %q, error = %v; want 23", data, err)
	}
	if !waitFor(time.Second, func() bool { return processGone(childPID) }) {
		t.Fatal("descendant survived supervisor cleanup after leader exit")
	}
	if _, err := os.Stat(survivedPath); !os.IsNotExist(err) {
		t.Fatalf("descendant completed instead of being killed: %v", err)
	}
}

func TestReadTmuxExitStatus(t *testing.T) {
	t.Parallel()
	t.Run("valid", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			content string
			want    int
		}{
			{content: "0\n", want: 0},
			{content: "127\n", want: 127},
			{content: "255\n", want: 255},
		} {
			path := filepath.Join(t.TempDir(), "status")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readTmuxExitStatus(path)
			if err != nil {
				t.Fatalf("readTmuxExitStatus(%q): %v", tc.content, err)
			}
			if got != tc.want {
				t.Fatalf("readTmuxExitStatus(%q) = %d, want %d", tc.content, got, tc.want)
			}
		}
	})

	t.Run("invalid", func(t *testing.T) {
		t.Parallel()
		tests := []struct {
			name    string
			content string
		}{
			{name: "empty"},
			{name: "malformed", content: "not-a-status\n"},
			{name: "negative", content: "-1\n"},
			{name: "out of range", content: "256\n"},
			{name: "leading whitespace", content: " 1\n"},
			{name: "trailing data", content: "1\n2\n"},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				path := filepath.Join(t.TempDir(), "status")
				if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
				if got, err := readTmuxExitStatus(path); err == nil || got != -1 {
					t.Fatalf("readTmuxExitStatus(%q) = (%d, %v), want (-1, error)", tc.content, got, err)
				}
			})
		}
	})

	t.Run("missing", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "missing")
		if got, err := readTmuxExitStatus(path); err == nil || got != -1 {
			t.Fatalf("readTmuxExitStatus(missing) = (%d, %v), want (-1, error)", got, err)
		}
	})
}

func TestRunTmuxSupervisorKillsOwnedHarnessGroupOnHUP(t *testing.T) {
	// The harness ignores TERM, so only the TERM wait separates HUP from KILL.
	shortenTmuxSupervisorWaits(t, 300*time.Millisecond)
	dir := t.TempDir()
	harness := filepath.Join(dir, "bounded-harness.sh")
	// Each process ignores the signals before it writes its marker, so the HUP
	// sent once both markers exist cannot end the leader through TERM.
	if err := os.WriteFile(harness, []byte(`#!/bin/sh
trap '' TERM HUP INT
printf '%s\n' "$$" > "$1"
/bin/sh -c 'trap '\'''\'' TERM HUP INT; printf '\''%s\n'\'' "$$" > "$1"; i=0; while [ "$i" -lt 100 ]; do sleep 0.05; i=$((i + 1)); done' child "$2" &
wait
`), 0o755); err != nil {
		t.Fatal(err)
	}
	leaderMarker := filepath.Join(dir, "leader.pid")
	childMarker := filepath.Join(dir, "child.pid")
	statusPath := filepath.Join(dir, tmuxExitStatusFilename)
	done := make(chan struct{})
	var supervisorErr error
	go func() {
		supervisorErr = RunTmuxSupervisor("supervised", statusPath, []string{harness, leaderMarker, childMarker})
		close(done)
	}()
	t.Cleanup(func() {
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			t.Error("bounded supervisor cleanup did not finish")
		}
	})

	readPID := func(path string) int {
		t.Helper()
		pid := waitForPIDFile(path, 2*time.Second)
		if pid <= 1 {
			t.Fatalf("missing valid pid marker %s", path)
		}
		return pid
	}
	leaderPID := readPID(leaderMarker)
	childPID := readPID(childMarker)
	if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("supervisor did not stop after HUP")
	}
	if supervisorErr != nil {
		t.Fatal(supervisorErr)
	}
	for _, pid := range []int{leaderPID, childPID} {
		if !waitFor(2*time.Second, func() bool { return processGone(pid) }) {
			t.Fatalf("owned harness process %d survived supervisor", pid)
		}
	}
	data, err := os.ReadFile(statusPath)
	if err != nil || string(data) != "137\n" {
		t.Fatalf("status = %q, error = %v; want 137", data, err)
	}
}

func waitFor(d time.Duration, f func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Millisecond * 10) {
		if f() {
			return true
		}
	}
	return f()
}

func readNULTerminatedArgs(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[len(data)-1] != 0 {
		t.Fatal("captured argv is not NUL-terminated")
	}
	parts := strings.Split(string(data[:len(data)-1]), "\x00")
	return parts
}

func TestTmuxLogDrainTimeoutWarns(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	if err := os.Mkdir(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		waitTmuxLog(dir, filepath.Join(logs, "private-pane"))
	})
	data, err := os.ReadFile(filepath.Join(logs, "shim.log"))
	if err != nil {
		t.Fatal(err)
	}
	_, message, _ := strings.Cut(string(data), " ")
	if message != "WARN tmux log drain timed out, journal may be incomplete\n" {
		t.Fatalf("unexpected shim log %q", data)
	}
}

func TestProcessDeadlineAndReport(t *testing.T) {
	s := &processShim{}
	client := Dial(serveShortSocket(t, s))
	if err := client.SetHardDeadline(formatTime(time.Now())); err == nil {
		t.Fatal("set deadline without a watchdog")
	}
	if r, err := client.Report(); err != nil || r.Finished || r.Result != nil {
		t.Fatalf("running: %+v, %v", r, err)
	}
	fired := make(chan struct{})
	s.mu.Lock()
	s.watchdog = newDeadlineWatchdog(time.Time{}, func() { close(fired) })
	s.mu.Unlock()
	defer s.watchdog.Stop()
	if err := client.SetHardDeadline("bad"); err == nil {
		t.Fatal("accepted malformed deadline")
	}
	if err := client.SetHardDeadline(formatTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fired:
	case <-time.After(time.Second):
		t.Fatal("watchdog never fired")
	}
	s.mu.Lock()
	s.finished, s.result = true, &IterationResult{ExitCode: 137, TerminationReason: "hard_timeout"}
	s.mu.Unlock()
	if r, err := client.Report(); err != nil || !r.Finished || r.Result == nil || *r.Result != *s.result {
		t.Fatalf("completed: %+v, %v", r, err)
	}
}

func TestObserveAlreadyExitedHarness(t *testing.T) {
	cmd := exec.Command("/bin/true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	pid := cmd.Process.Pid
	if !waitFor(2*time.Second, func() bool { return hasProcessState(pid, 'Z') }) {
		t.Fatal("child did not exit")
	}
	done := make(chan error, 1)
	go func() { done <- waitChildExit(pid) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missed child exit before observation")
	}
}
