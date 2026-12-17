package modulehost

import "golang.org/x/sys/unix"

// peerPID returns the pid of the peer of the connected unix socket fd.
func peerPID(fd int) (int, error) {
	return unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
}
