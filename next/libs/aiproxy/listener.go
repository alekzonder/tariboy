package aiproxy

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// ListenerFile gives the shim an independent descriptor to hold until its run ends.
func (p *Proxy) ListenerFile() (*os.File, error) {
	// TCPListener.File().Fd() clears O_NONBLOCK on the shared socket during exec.
	raw, err := p.listener.SyscallConn()
	if err != nil {
		return nil, err
	}
	var fd int
	if controlErr := raw.Control(func(s uintptr) {
		fd, err = unix.FcntlInt(s, unix.F_DUPFD_CLOEXEC, 0)
	}); controlErr != nil {
		return nil, controlErr
	}
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "proxy"), nil
}

func recoverListener(db *proxyDB, addr string, recover func(string) (net.Listener, error)) (net.Listener, error) {
	var tokens []string
	if err := db.From("leases").Select("token").Prepared(true).ScanValsContext(context.Background(), &tokens); err != nil {
		return nil, err
	}
	for _, token := range tokens {
		ln, err := recover(token)
		if err != nil {
			continue
		}
		if _, ok := ln.(*net.TCPListener); ok && ln.Addr().String() == addr {
			return ln, nil
		}
		ln.Close()
	}
	return nil, errors.New("cannot recover active proxy listener from a live shim")
}

func (p *Proxy) handle(w http.ResponseWriter, r *http.Request) {
	token, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if strings.HasPrefix(token, "p_") && (p.cfg.VerifyPeer == nil || !p.cfg.VerifyPeer(token, r.RemoteAddr, p.server.Addr)) {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	p.serve(w, r)
}
