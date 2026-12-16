package modulehost

import "golang.org/x/sys/unix"

// peerPID returns the pid of the peer of the connected unix socket fd.
func peerPID(fd int) (int, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(cred.Pid), nil
}
