package tasksmodule

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/modkit"
)

// orphanPoll is how often the worker checks whether a terminated orphan's
// process group is gone.
const orphanPoll = 50 * time.Millisecond

// terminateIfOrphan terminates the process pid when it is provably the script
// whose result file is resultFile. The process environment must prove ownership.
func (w *worker) terminateIfOrphan(pid int, resultFile string, stopDeadline time.Time, attrs ...any) {
	attrs = append(attrs, "pid", pid)
	if protectedOrphanPID(pid) {
		w.log.Warn("a recorded workflow script pid is protected; the worker never signals it", attrs...)
		return
	}
	if _, err := os.Stat(filepath.Join(procRoot, "self")); err != nil {
		w.log.Warn("cannot prove a recorded workflow script process is the run's script without /proc; it is not signalled", attrs...)
		return
	}
	if !isRunScript(pid, resultFile) {
		return
	}
	w.log.Warn("terminate a workflow script left running by a previous daemon", attrs...)
	terminateOrphan(pid, resultFile, stopDeadline)
}

// protectedOrphanPID reports whether pid must never be signalled as an
// orphan, whatever its environment says: init, the daemon itself, the
// daemon's process group, or any process in that group.
func protectedOrphanPID(pid int) bool {
	group := syscall.Getpgrp()
	if pid <= 1 || pid == os.Getppid() || pid == os.Getpid() || pid == group {
		return true
	}
	pgid, err := syscall.Getpgid(pid)
	return err == nil && pgid == group
}

// isRunScript reports whether process pid is alive and has
// TARIBOY_RESULT_FILE=resultFile in its environment, which only the run's
// script and the children it started carry.
func isRunScript(pid int, resultFile string) bool {
	environ, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return false
	}
	want := []byte("TARIBOY_RESULT_FILE=" + resultFile)
	for _, entry := range bytes.Split(environ, []byte{0}) {
		if bytes.Equal(entry, want) {
			return true
		}
	}
	return false
}

// terminateOrphan stops the process group of a proven script: SIGTERM, up to
// killGrace for the group to end, then SIGKILL. Before SIGKILL it proves the
// group is still the script's: either the leader still carries the run's
// environment, or the leader is gone while the group lives on, which keeps its
// id from being reused.
func terminateOrphan(pid int, resultFile string, stopDeadline time.Time) {
	modkit.WarnCleanup(nil, "terminate orphaned script group", syscall.Kill(-pid, syscall.SIGTERM), "pid", pid)
	deadline := time.Now().Add(killGrace)
	if !stopDeadline.IsZero() && stopDeadline.Before(deadline) {
		deadline = stopDeadline
	}
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(min(orphanPoll, time.Until(deadline)))
	}
	if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
		return
	}
	leaderGone := errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
	if leaderGone || isRunScript(pid, resultFile) {
		modkit.WarnCleanup(nil, "kill orphaned script group", syscall.Kill(-pid, syscall.SIGKILL), "pid", pid)
	}
}
