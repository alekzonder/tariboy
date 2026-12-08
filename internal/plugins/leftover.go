package plugins

import (
	"errors"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/alekzonder/tariboy/internal/tidy"
)

// leftoverPoll is how often stopLeftover checks whether the process is gone.
const leftoverPoll = 50 * time.Millisecond

// evictLeftover stops a process that still listens on the plugin's socket
// before a new life starts. Plugins run in their own session, so a daemon that
// was SIGKILLed never stopped them; without this the new life removes the
// socket file, listens again and runs beside the old process, which keeps its
// timers, its outgoing connections and its files. The holder is found from
// the socket's peer credentials, so only the process that really listens on
// this plugin's socket is signalled: its process group gets SIGTERM, then
// SIGKILL after the stop grace.
func (h *Host) evictLeftover(name, sock string) {
	pid, ok := socketHolder(sock)
	if !ok {
		return
	}
	h.cfg.Log.Warn("plugin socket held by a leftover process; stopping it before the new start",
		"plugin", name, "pid", pid)
	stopLeftover(pid, defaultStopGrace)
}

// socketHolder returns the pid of the process listening on the unix socket
// sock. A missing socket, one nobody listens on, or a holder that is this
// process or pid 1 reports false.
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
	if pid <= 1 || pid == os.Getpid() {
		return 0, false
	}
	return pid, true
}

// stopLeftover sends SIGTERM to the process group of pid (to pid alone when
// it leads no group), waits up to grace for it to exit, then sends SIGKILL.
func stopLeftover(pid int, grace time.Duration) {
	target := pid
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		target = -pid
	}
	tidy.Log(nil, "terminate leftover plugin process", syscall.Kill(target, syscall.SIGTERM), "pid", pid)
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return
		}
		time.Sleep(leftoverPoll)
	}
	tidy.Log(nil, "kill leftover plugin process", syscall.Kill(target, syscall.SIGKILL), "pid", pid)
}
