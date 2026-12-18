//go:build tmux

// Tests in this file drive a real tmux server. They compile only with
// `go test -tags tmux` and still skip when no tmux binary is installed.

package shim

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func buildShimBinary(t *testing.T, _ string) string {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestTmuxSupervisorGivesHarnessForegroundTerminal(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux unavailable")
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", t.TempDir())

	dir := t.TempDir()
	shimBin := buildShimBinary(t, dir)
	harness := filepath.Join(dir, "interactive-harness.sh")
	if err := os.WriteFile(harness, []byte(`#!/bin/sh
printf '%s\n' "$$" > "$1"
trap 'printf int > "$3"; exit 23' INT
trap 'printf ttin > "$4"; exit 24' TTIN
IFS= read -r line
printf '%s\n' "$line" > "$2"
i=0
while [ "$i" -lt 120 ]; do /bin/sleep 0.05; i=$((i + 1)); done
`), 0o700); err != nil {
		t.Fatal(err)
	}
	session := "shim-foreground"
	pidPath := filepath.Join(dir, "harness.pid")
	inputPath := filepath.Join(dir, "input")
	intPath := filepath.Join(dir, "int")
	ttinPath := filepath.Join(dir, "ttin")
	statusPath := filepath.Join(dir, "harness.status")
	supervisorErrPath := filepath.Join(dir, "supervisor.stderr")
	runTmux := func(args ...string) error { return exec.Command(tmux, args...).Run() }

	var pids []int
	t.Cleanup(func() {
		if output, err := exec.Command(tmux, "list-panes", "-t", "="+session, "-F", "#{pane_pid}").Output(); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(output))); err == nil && pid > 1 {
				pids = append(pids, pid)
			}
		}
		_ = runTmux("kill-session", "-t", "="+session)
		_ = runTmux("kill-server")
		deadline := time.Now().Add(8 * time.Second)
		for _, pid := range pids {
			if !waitFor(time.Until(deadline), func() bool { return syscall.Kill(pid, 0) != nil }) {
				t.Errorf("bounded interactive process %d survived cleanup", pid)
			}
		}
	})
	command := shellJoin([]string{shimBin, TmuxSupervisorMode, session, statusPath, "--", harness, pidPath, inputPath, intPath, ttinPath}) + " 2>" + shellQuote(supervisorErrPath)
	if err := runTmux("new-session", "-d", "-s", session, command); err != nil {
		t.Fatal(err)
	}

	readPID := func(path string) int {
		t.Helper()
		pid := waitForPIDFile(path, 2*time.Second)
		if pid <= 1 {
			t.Fatalf("missing valid pid marker %s", path)
		}
		return pid
	}
	harnessPID := readPID(pidPath)
	pids = append(pids, harnessPID)
	supervisorOutput, err := exec.Command(tmux, "list-panes", "-t", "="+session, "-F", "#{pane_pid}").Output()
	if err != nil {
		t.Fatal(err)
	}
	supervisorPID, err := strconv.Atoi(strings.TrimSpace(string(supervisorOutput)))
	if err != nil || supervisorPID <= 1 || supervisorPID == harnessPID {
		t.Fatalf("supervisor pid = %q, harness pid = %d", supervisorOutput, harnessPID)
	}
	pids = append(pids, supervisorPID)
	paneTarget := "=" + session + ":"

	sendErr := runTmux("send-keys", "-t", paneTarget, "-l", "--", "typed input")
	if sendErr == nil {
		sendErr = runTmux("send-keys", "-t", paneTarget, "Enter")
	}
	waitFor(2*time.Second, func() bool {
		data, err := os.ReadFile(inputPath)
		return err == nil && string(data) == "typed input\n"
	})
	if data, err := os.ReadFile(inputPath); err != nil || string(data) != "typed input\n" {
		ttin, _ := os.ReadFile(ttinPath)
		supervisorErr, _ := os.ReadFile(supervisorErrPath)
		status, _ := os.ReadFile(statusPath)
		pane, _ := exec.Command(tmux, "list-panes", "-t", "="+session, "-F", "dead=#{pane_dead} status=#{pane_dead_status} signal=#{pane_dead_signal}").Output()
		t.Fatalf("harness did not read pane input (input=%q, ttin=%q, status=%q, read_error=%v, send_error=%v, supervisor_error=%q, pane=%q)", data, ttin, status, err, sendErr, supervisorErr, pane)
	}
	if syscall.Kill(supervisorPID, 0) != nil {
		t.Fatal("supervisor exited before its harness")
	}
	if _, err := os.Stat(statusPath); !os.IsNotExist(err) {
		t.Fatalf("supervisor wrote status before harness exit: %v", err)
	}

	if err := runTmux("send-keys", "-t", paneTarget, "C-c"); err != nil {
		t.Fatal(err)
	}
	if waitFor(2*time.Second, func() bool {
		data, statusErr := os.ReadFile(statusPath)
		_, intErr := os.Stat(intPath)
		return intErr == nil && statusErr == nil && string(data) == "23\n"
	}) {
		return
	}
	data, statusErr := os.ReadFile(statusPath)
	_, intErr := os.Stat(intPath)
	t.Fatalf("terminal C-c did not reach harness (status=%q, status_error=%v, int_error=%v)", data, statusErr, intErr)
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
