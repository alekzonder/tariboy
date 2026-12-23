package shim

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func serveShortSocket(t *testing.T, h Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "shimx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go Serve(l, h)
	return sock
}

func TestHarnessExitedRPCClosesWaitChannelOnce(t *testing.T) {
	s := &processShim{supervisorToken: "run", harnessExited: make(chan struct{})}
	sock := serveShortSocket(t, s)
	for i := 0; i < 2; i++ {
		if err := Dial(sock).NotifyHarnessExited("run"); err != nil {
			t.Fatalf("report %d: %v", i, err)
		}
	}
	select {
	case <-s.harnessExited:
	default:
		t.Fatal("harness exit report did not close the wait channel")
	}
}

func TestHarnessExitedRPCUnsupportedByProcessShim(t *testing.T) {
	sock := serveShortSocket(t, &fakeHandler{})
	if err := Dial(sock).NotifyHarnessExited("run"); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("report error = %v, want unsupported", err)
	}
}

func TestRunTmuxSupervisorReportsExitAfterStatusAndHidesSocket(t *testing.T) {
	s := &processShim{supervisorToken: "run", harnessExited: make(chan struct{})}
	sock := serveShortSocket(t, s)
	t.Setenv(tmuxSupervisorSockEnv, sock)
	t.Setenv(tmuxSupervisorTokenEnv, "run")
	dir := t.TempDir()
	statusPath := filepath.Join(dir, "status")
	envPath := filepath.Join(dir, "harness-env")
	harness := []string{"/bin/sh", "-c", `printf '%s' "${` + tmuxSupervisorSockEnv + `-unset}${` + tmuxSupervisorTokenEnv + `-unset}" > "$1"; exit 3`, "harness", envPath}
	if err := RunTmuxSupervisor("managed", statusPath, harness); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.harnessExited:
	default:
		t.Fatal("supervisor did not report harness exit")
	}
	if status, err := readTmuxExitStatus(statusPath); err != nil || status != 3 {
		t.Fatalf("status = %d, %v; want 3", status, err)
	}
	if env, err := os.ReadFile(envPath); err != nil || string(env) != "unsetunset" {
		t.Fatalf("harness saw %s, %s = %q, %v; want both removed", tmuxSupervisorSockEnv, tmuxSupervisorTokenEnv, env, err)
	}
}

func TestRunTmuxSupervisorIgnoresUnreachableExitSocket(t *testing.T) {
	t.Setenv(tmuxSupervisorSockEnv, filepath.Join(t.TempDir(), "absent.sock"))
	statusPath := filepath.Join(t.TempDir(), "status")
	if err := RunTmuxSupervisor("managed", statusPath, []string{"/bin/sh", "-c", "exit 0"}); err != nil {
		t.Fatalf("supervisor error = %v; the exit report is best-effort", err)
	}
	if status, err := readTmuxExitStatus(statusPath); err != nil || status != 0 {
		t.Fatalf("status = %d, %v; want 0", status, err)
	}
}

func TestHarnessStartedRPCSetsStatusPIDUntilExit(t *testing.T) {
	s := &processShim{supervisorToken: "run", harnessExited: make(chan struct{})}
	sock := serveShortSocket(t, s)
	if st := s.Status(); st.PID != 0 {
		t.Fatalf("pid before start = %d; want 0", st.PID)
	}
	if err := Dial(sock).NotifyHarnessStarted(4242, "run"); err != nil {
		t.Fatal(err)
	}
	if st, err := Dial(sock).Status(); err != nil || st.PID != 4242 {
		t.Fatalf("status = %+v, %v; want pid 4242", st, err)
	}
	if err := Dial(sock).NotifyHarnessExited("run"); err != nil {
		t.Fatal(err)
	}
	if err := Dial(sock).NotifyHarnessStarted(8484, "run"); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.PID != 0 {
		t.Fatalf("pid after exit = %d; want 0", st.PID)
	}
}

func TestHarnessStartedRPCUnsupportedByProcessShim(t *testing.T) {
	sock := serveShortSocket(t, &fakeHandler{})
	if err := Dial(sock).NotifyHarnessStarted(1, "run"); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("report error = %v, want unsupported", err)
	}
}

// The supervisor reports the pid of the harness it started.
func TestRunTmuxSupervisorReportsHarnessPID(t *testing.T) {
	s := &processShim{supervisorToken: "run", harnessExited: make(chan struct{})}
	sock := serveShortSocket(t, s)
	t.Setenv(tmuxSupervisorSockEnv, sock)
	t.Setenv(tmuxSupervisorTokenEnv, "run")
	dir := t.TempDir()
	pidPath := filepath.Join(dir, "pid")
	// The harness waits until the shim knows a pid, then records its own.
	harness := []string{"/bin/sh", "-c", `printf '%s' "$$" > "$1"; sleep 0.3`, "harness", pidPath}
	done := make(chan error, 1)
	go func() { done <- RunTmuxSupervisor("managed", filepath.Join(dir, "status"), harness) }()
	var reported int
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline) && reported == 0; time.Sleep(10 * time.Millisecond) {
		reported = s.Status().PID
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(raw)); reported == 0 || strconv.Itoa(reported) != want {
		t.Fatalf("reported pid = %d; want harness pid %s", reported, want)
	}
}

// The RPC socket belongs to the agent, not to one shim run: a pane supervisor
// left over from the previous iteration reports on the socket of the next
// shim. Only reports with this run's token change the shim's state.
func TestTmuxShimIgnoresForeignSupervisorReport(t *testing.T) {
	iter := t.TempDir()
	if err := os.MkdirAll(filepath.Join(iter, "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &processShim{iterationDir: iter, supervisorToken: "mine", harnessExited: make(chan struct{})}
	sock := serveShortSocket(t, s)
	for _, token := range []string{"previous", ""} {
		if err := Dial(sock).NotifyHarnessStarted(4242, token); err == nil {
			t.Fatalf("start report with token %q accepted", token)
		}
		if err := Dial(sock).NotifyHarnessExited(token); err == nil {
			t.Fatalf("exit report with token %q accepted", token)
		}
	}
	select {
	case <-s.harnessExited:
		t.Fatal("a foreign exit report closed the wait channel")
	default:
	}
	if st := s.Status(); st.PID != 0 {
		t.Fatalf("a foreign start report set pid %d", st.PID)
	}
	if log, _ := os.ReadFile(filepath.Join(iter, "logs", "shim.log")); !strings.Contains(string(log), "WARN ignore harness_exited from another supervisor") {
		t.Fatalf("shim.log = %q; want the ignored report", log)
	}
	if err := Dial(sock).NotifyHarnessStarted(4242, "mine"); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.PID != 4242 {
		t.Fatalf("pid = %d; want 4242", st.PID)
	}
	if err := Dial(sock).NotifyHarnessExited("mine"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.harnessExited:
	default:
		t.Fatal("own exit report did not close the wait channel")
	}
}
