package daemon

import (
	"net"
	"syscall"
	"testing"
)

func TestProxyProcessGroup(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	client, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer := c.RemoteAddr().String()
	if !ownsConnection(syscall.Getpgrp(), peer, l.Addr().String()) || ownsConnection(1, peer, l.Addr().String()) {
		t.Fatal(peer)
	}
}
