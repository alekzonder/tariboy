package scriptproto

import (
	"errors"

	"golang.org/x/sys/unix"
)

// WaitExit blocks until the child pid has exited, without reaping it.
func WaitExit(pid int) {
	_, _ = waitExit(pid, 0)
}

// Exited checks whether the child pid has exited, without waiting or reaping.
func Exited(pid int) (bool, error) {
	return waitExit(pid, unix.WNOHANG)
}

func waitExit(pid, flags int) (bool, error) {
	var info unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT|flags, nil)
		if !errors.Is(err, unix.EINTR) {
			// WNOHANG leaves the signal number zero when the child is running.
			return info.Signo != 0, err
		}
	}
}
