package shim

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestProxyListenerSurvivesRestart(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "proxy-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	f, err := ln.File()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	defer ln.Close()
	stop, err := holdProxy(f, filepath.Join(dir, "shim.sock"), "http://"+addr+"/token/v1")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	ln.Close()
	if l, err := net.Listen("tcp", addr); err == nil {
		l.Close()
		t.Fatal("port lost")
	}
	if l, err := RecoverProxy(dir, "other"); err == nil {
		l.Close()
		t.Fatal("wrong owner")
	}
	l, err := RecoverProxy(dir, "token")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Addr().String() != addr {
		t.Fatal(l.Addr())
	}
}
