package modulehost

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/alekzonder/tariboy/internal/tidy"
)

// leftoverPoll is how often stopLeftover checks whether the process is gone.
const leftoverPoll = 50 * time.Millisecond

// procInfo is what the host knows of a process when it decides whether the
// process is a leftover of one of its modules. An empty exe or cwd is unknown.
// scripts are the script arguments of an interpreted module; only darwin,
// which cannot read the working directory, fills them.
type procInfo struct {
	ruid, ppid int
	exe, cwd   string
	scripts    []string
}

// evictLeftover stops a process from an earlier daemon life that still
// listens on the module's socket, before a new life starts. Modules run in
// their own session, so a daemon that was SIGKILLed never stopped them;
// without this the new life removes the socket file, listens again and runs
// beside the old process.
//
// The peer credentials of the socket name the pid that called listen(), which
// is not always the current holder: that process may have exited while a
// descendant kept the descriptor, and its pid may since belong to someone
// else. So the pid is signalled only when verifyLeftover proves it is this
// module's process; otherwise the host logs why and starts anyway, leaving
// the process alone.
func (h *Host) evictLeftover(name, sock string) {
	pid, ok := socketHolder(sock)
	if !ok {
		return
	}
	verify := func() error { return verifyLeftover(pid, h.dir(name)) }
	if err := verify(); err != nil {
		h.cfg.Log.Warn("module socket held by a process that is not provably the module's; leaving it alone",
			"module", name, "pid", pid, "reason", err.Error())
		return
	}
	h.cfg.Log.Warn("module socket held by a leftover module process; stopping it before the new start",
		"module", name, "pid", pid)
	stopLeftover(pid, defaultStopGrace, verify)
}

// socketHolder returns the pid that listens on the unix socket sock, as the
// socket's peer credentials report it. A missing socket or one nobody listens
// on reports false.
func socketHolder(sock string) (int, bool) {
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return 0, false
	}
	defer conn.Close()
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var pid int
	var perr error
	if err := raw.Control(func(fd uintptr) { pid, perr = peerPID(int(fd)) }); err != nil || perr != nil {
		return 0, false
	}
	return pid, true
}

// verifyLeftover returns nil only when pid is provably a leftover process of
// the module whose directory is moduleDir: it is not init or the daemon, it
// runs as the daemon's real uid, the daemon did not start it (a life of this
// host is never a leftover), and its executable, its working directory or a
// script argument (see procInfo) lies inside moduleDir. Otherwise the error
// says what did not match.
func verifyLeftover(pid int, moduleDir string) error {
	self := os.Getpid()
	if pid <= 1 || pid == self {
		return fmt.Errorf("pid %d is init or the daemon", pid)
	}
	info, err := readProc(pid)
	if err != nil {
		return fmt.Errorf("process identity unavailable: %w", err)
	}
	if info.ruid != os.Getuid() {
		return fmt.Errorf("real uid %d is not the daemon's %d", info.ruid, os.Getuid())
	}
	if startedBy(pid, info, self) {
		return errors.New("the process was started by this daemon")
	}
	dir, err := filepath.EvalSymlinks(moduleDir)
	if err != nil {
		return fmt.Errorf("resolve module dir: %w", err)
	}
	if insideDir(info, dir) {
		return nil
	}
	return fmt.Errorf("executable %q, working directory %q and script arguments %q are outside %s",
		info.exe, info.cwd, info.scripts, dir)
}

// insideDir reports whether the executable, the working directory or one of
// the script arguments of info lies inside the resolved directory dir.
func insideDir(info procInfo, dir string) bool {
	if within(info.exe, dir) || within(info.cwd, dir) {
		return true
	}
	for _, s := range info.scripts {
		if within(s, dir) {
			return true
		}
	}
	return false
}

// startedBy reports whether daemon pid self is the parent of pid or of the
// leader of pid's session (the process a life spawns with setsid).
func startedBy(pid int, info procInfo, self int) bool {
	if info.ppid == self {
		return true
	}
	sid, err := unix.Getsid(pid)
	if err != nil || sid == pid || sid <= 1 {
		return false
	}
	leader, err := readProc(sid)
	return err == nil && leader.ppid == self
}

// within reports whether path, after resolving symlinks, is dir or lies
// under it. A sibling such as <dir>-other is not within dir.
func within(path, dir string) bool {
	if path == "" || !filepath.IsAbs(path) {
		return false
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	path = filepath.Clean(path)
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// stopLeftover sends SIGTERM to the process group of the verified pid (to pid
// alone when it leads no group) and waits up to grace for it to end, then
// sends SIGKILL. Before the SIGKILL the leader is verified again, as its pid
// may have been recycled during the grace: a leader that no longer verifies
// is not signalled. Group members that outlive the leader are killed through
// the group id, which the kernel does not hand to a new process while the
// group still exists.
func stopLeftover(pid int, grace time.Duration, verify func() error) {
	group := false
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		group = true
	}
	target := pid
	if group {
		target = -pid
	}
	tidy.Log(nil, "terminate leftover module process", syscall.Kill(target, syscall.SIGTERM), "pid", pid)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if gone(target) {
			return
		}
		time.Sleep(leftoverPoll)
	}
	killLeftover(pid, group, verify)
}

// killLeftover is the final SIGKILL of stopLeftover.
func killLeftover(pid int, group bool, verify func() error) {
	if gone(pid) {
		if group && !gone(-pid) {
			tidy.Log(nil, "kill leftover module process group", syscall.Kill(-pid, syscall.SIGKILL), "pgid", pid)
		}
		return
	}
	if err := verify(); err != nil {
		tidy.Log(nil, "leftover module process changed during the stop grace; not killed", err, "pid", pid)
		return
	}
	target := pid
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid && group {
		target = -pid
	}
	tidy.Log(nil, "kill leftover module process", syscall.Kill(target, syscall.SIGKILL), "pid", pid)
}

// gone reports whether no process (pid > 0) or no group member (pid < 0) is
// left to signal.
func gone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
