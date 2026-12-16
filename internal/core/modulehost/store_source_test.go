package modulehost

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func storeSourceToken(t *testing.T, h *Host) string {
	t.Helper()
	token, err := h.cfg.Tokens.mint(Identity{Name: "stores", Protocol: modproto.ProtocolV2, Bundled: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.cfg.Tokens.Revoke(token) })
	return token
}

func storeSourceHost(t *testing.T) (*Host, *runningModule, func(bool) error) {
	t.Helper()
	h := moduleHost(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	rp := &runningModule{ctx: ctx, cancel: cancel, state: "running", token: storeSourceToken(t, h)}
	h.running["stores"] = rp
	t.Cleanup(func() {
		cancel()
		delete(h.running, "stores")
	})
	h.supervised["stores"] = &supervisedModule{provider: bundled.Stores("")}
	m := Manifest{Name: "stores", ProtocolVersion: modproto.ProtocolV2}
	return h, rp, h.supervisedActivation(rp, m, "")
}

func pinStoreSource(t *testing.T, h *Host, ctx context.Context) storesource.Pin {
	t.Helper()
	p, ok := h.PinStoreSource(ctx)
	if !ok || !p.Alive() {
		t.Fatal("live Stores provider unavailable")
	}
	t.Cleanup(p.Release)
	return p
}

func noStoreSource(t *testing.T, h *Host, ctx context.Context) {
	t.Helper()
	if p, ok := h.PinStoreSource(ctx); ok || p != nil {
		t.Fatal("accepted unavailable Stores provider")
	}
}

func checkStoreSourceEnded(t *testing.T, pin storesource.Pin) {
	t.Helper()
	if pin.Alive() {
		t.Fatal("stale pin still live")
	}
	select {
	case <-pin.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("pin context not cancelled")
	}
}

func TestStoreSourceRequiresSupervisedActivation(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	noStoreSource(t, h, t.Context())
	// An ordinary module can be running and announced under this name.
	rp := &runningModule{ctx: t.Context(), state: "running", token: storeSourceToken(t, h)}
	h.running["stores"], h.serving["stores"] = rp, rp
	defer delete(h.running, "stores")
	noStoreSource(t, h, t.Context())

	host, _, activate := storeSourceHost(t)
	noStoreSource(t, host, t.Context())
	if err := activate(true); err != nil {
		t.Fatal(err)
	}
	pin := pinStoreSource(t, host, t.Context())
	if err := activate(false); err != nil {
		t.Fatal(err)
	}
	checkStoreSourceEnded(t, pin)
	noStoreSource(t, host, t.Context())
}

func TestStoreSourceCancellation(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"caller", "release", "process", "parent", "exit", "revoke"} {
		t.Run(cause, func(t *testing.T) {
			h, rp, activate := storeSourceHost(t)
			exit := make(chan struct{})
			h.supervised["stores"].exit = exit
			if err := activate(true); err != nil {
				t.Fatal(err)
			}
			defer activate(false)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			pin := pinStoreSource(t, h, ctx)
			id := resolveLiveToken(t, h.cfg.Tokens, rp.token)
			if h.HasActiveTools(id) {
				t.Fatal("source granted the shutdown exception for agent tools")
			}
			switch cause {
			case "caller":
				cancel()
				noStoreSource(t, h, ctx)
			case "release":
				pin.Release()
				pin.Release()
			case "process":
				rp.cancel()
			case "parent":
				h.rootCancel()
			case "exit":
				close(exit)
			case "revoke":
				h.cfg.Tokens.Revoke(rp.token)
			}
			checkStoreSourceEnded(t, pin)
			if cause == "release" || cause == "caller" {
				pinStoreSource(t, h, t.Context())
			} else {
				noStoreSource(t, h, t.Context())
			}
		})
	}
}

func TestStoreSourceSameSocketReplacement(t *testing.T) {
	t.Parallel()
	h, rp, activate := storeSourceHost(t)
	if err := os.MkdirAll(h.cfg.EmbeddedSocketDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := activate(true); err != nil {
		t.Fatal(err)
	}
	first := pinStoreSource(t, h, t.Context())
	// A supervisor restart reuses the process record. The old token is
	// deliberately still live, so cancellation alone cannot detect this.
	listener, err := net.Listen("unix", h.SocketPath("stores"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	old, err := first.(*storeSourcePin).dial(t.Context(), func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			t.Fatal(err)
		}
		rp.token = storeSourceToken(t, h)
		return conn, nil
	})
	if old != nil || !errors.Is(err, ErrNotRunning) {
		t.Fatalf("dial across token replacement = %v, %v", old, err)
	}
	if first.Alive() {
		t.Fatal("accepted a replacement token")
	}
	noStoreSource(t, h, t.Context())
	if err := activate(false); err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.Listen("unix", h.SocketPath("stores"))
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if err := activate(true); err != nil {
		t.Fatal(err)
	}
	defer activate(false)
	next := pinStoreSource(t, h, t.Context())
	checkStoreSourceEnded(t, first)
	if conn, err := first.DialContext(t.Context(), "", ""); err == nil || conn != nil {
		t.Fatal("old pin connected to replacement socket")
	}
	first.Release()
	conn, err := next.DialContext(t.Context(), "tcp", "module:80")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !next.Alive() || conn.RemoteAddr().String() != replacement.Addr().String() {
		t.Fatal("wrong socket or late release invalidated the replacement")
	}
}

func TestStoreSourceDrainsOnlyPendingDial(t *testing.T) {
	t.Parallel()
	h, _, activate := storeSourceHost(t)
	if err := activate(true); err != nil {
		t.Fatal(err)
	}
	pin := pinStoreSource(t, h, t.Context())
	entered, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	client, peer := net.Pipe()
	defer peer.Close()
	defer client.Close()
	result := make(chan error, 1)
	go func() {
		_, err := pin.(*storeSourcePin).dial(t.Context(), func(ctx context.Context, _, _ string) (net.Conn, error) {
			close(entered)
			<-ctx.Done()
			<-resume
			return client, nil // connection completed concurrently with cancellation
		})
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dial never started")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- activate(false) }()
	select {
	case <-pin.Context().Done():
	case <-time.After(5 * time.Second):
		t.Fatal("withdrawal never cancelled the source")
	}
	if !testutil.WaitFor(5*time.Second, func() bool {
		h.moduleMu.Lock()
		defer h.moduleMu.Unlock()
		c := h.supervised["stores"].calls
		return c == nil || c.stopping
	}) {
		t.Fatal("drain did not start")
	}
	noStoreSource(t, h, t.Context())
	select {
	case <-stopped:
		t.Fatal("socket released with a dial still pending")
	default:
	}
	unblock()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("returned a stale connection to the caller")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending dial did not get cancelled")
	}
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("stale connection was not closed: %v", err)
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("forgotten pin blocked shutdown")
	}
}

func TestStoreSourceRejectsUnverifiedLife(t *testing.T) {
	h, rp, activate := storeSourceHost(t)
	token, err := h.cfg.Tokens.mint(Identity{Name: "stores", Protocol: modproto.ProtocolV2, Bundled: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer h.cfg.Tokens.Revoke(token)
	rp.token = token
	if err := activate(true); err != nil {
		t.Fatal(err)
	}
	defer activate(false)
	if _, _, release, ok := h.AgentSocket("stores"); ok {
		release()
		t.Error("unverified build admitted")
	}
	noStoreSource(t, h, t.Context())
}
