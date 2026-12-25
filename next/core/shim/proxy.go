package shim

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func proxySocket(dir, token string) string {
	h := sha256.Sum256([]byte(token))
	return filepath.Join(dir, fmt.Sprintf("p%x", h[:12]))
}

// Keep the port bound across a daemon crash without accepting any model traffic here.
func holdProxy(f *os.File, socket, base string) (func(), error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, errors.New("invalid proxy address")
	}
	token, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	path := proxySocket(filepath.Dir(socket), token)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			c.SetWriteDeadline(time.Now().Add(time.Second))
			c.WriteMsgUnix([]byte(socket), unix.UnixRights(int(f.Fd())), nil)
			c.Close()
		}
	}()
	return func() { l.Close(); <-done }, nil
}

func proxyOwner(dir, token string) (*os.File, string, error) {
	c, err := net.DialTimeout("unix", proxySocket(dir, token), time.Second)
	if err != nil {
		return nil, "", err
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	var data [128]byte
	control := make([]byte, unix.CmsgSpace(4))
	n, size, _, _, err := c.(*net.UnixConn).ReadMsgUnix(data[:], control)
	if err != nil {
		return nil, "", err
	}
	msgs, err := unix.ParseSocketControlMessage(control[:size])
	if err != nil || len(msgs) != 1 {
		return nil, "", errors.New("missing proxy descriptor")
	}
	fds, err := unix.ParseUnixRights(&msgs[0])
	if err != nil || len(fds) != 1 {
		for _, fd := range fds {
			unix.Close(fd)
		}
		return nil, "", errors.New("invalid proxy descriptor")
	}
	unix.CloseOnExec(fds[0])
	return os.NewFile(uintptr(fds[0]), "proxy"), string(data[:n]), nil
}

// RecoverProxy duplicates a surviving shim's TCP listener for a restarted daemon.
func RecoverProxy(dir, token string) (net.Listener, error) {
	f, _, err := proxyOwner(dir, token)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return net.FileListener(f)
}

// ProxyGroup returns the process group the supervisor still owns for this endpoint.
func ProxyGroup(dir, token string) int {
	f, socket, err := proxyOwner(dir, token)
	if err != nil {
		return 0
	}
	f.Close()
	if filepath.Dir(socket) != dir {
		return 0
	}
	for range 10 {
		st, err := Dial(socket).Status()
		if err != nil || !st.Running {
			return 0
		}
		if st.PID > 1 {
			return st.PID
		}
		// An exec child or tmux pane can send its first request before publishing its PID.
		time.Sleep(10 * time.Millisecond)
	}
	return 0
}
