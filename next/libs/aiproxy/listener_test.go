package aiproxy

import (
	"errors"
	"net"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestLeasePortRecovery(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := Open(dir, Config{})
	if err != nil {
		t.Fatal(err)
	}
	prepare(t, p, "agent", "iteration")
	addr := p.server.Addr
	f, err := p.ListenerFile()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// os/exec calls Fd on each ExtraFile before fork.
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_NONBLOCK == 0 {
		t.Fatal("passing listener to shim makes Accept block during shutdown", err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	fail := errors.New("lost listener")
	cfg := Config{RecoverListener: func(token string) (net.Listener, error) { return nil, fail }}
	if p, err := Open(dir, cfg); err == nil {
		p.Close()
		t.Fatal("missing listener accepted")
	}
	cfg.RecoverListener = func(token string) (net.Listener, error) { return net.FileListener(f) }
	p, err = Open(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.server.Addr != addr {
		t.Fatal(p.server.Addr)
	}
}
