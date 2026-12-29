package module

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"go.opentelemetry.io/otel/trace"
)

// output holds the latest 64 KiB for one supervisor, including automatic retries.
type output struct {
	mu    sync.Mutex
	data  []byte
	token []byte
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	// A token may start in the previous write. Mask it before trimming its prefix.
	start := max(0, len(o.data)-len(o.token)+1)
	o.data = append(o.data, p...)
	if len(o.token) > 0 && bytes.Contains(o.data[start:], o.token) {
		o.data = append(o.data[:start], bytes.ReplaceAll(o.data[start:], o.token, []byte("[redacted]"))...)
	}
	if n := len(o.data) - (64 << 10); n > 0 {
		o.data = o.data[n:]
	}
	return len(p), nil
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	// Withhold a possible split token only while this launch can still write.
	for n := min(len(o.data), len(o.token)-1); n > 0; n-- {
		if bytes.HasSuffix(o.data, o.token[:n]) {
			return string(o.data[:len(o.data)-n])
		}
	}
	return string(o.data)
}

func (o *output) rotate(token string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.token = []byte(token)
}

func (h *Host) supervise(ctx context.Context, r *run, m moduleproto.Manifest, started chan error) {
	defer r.cancel()
	for attempt := 0; attempt < 3; {
		launch, release, err := h.dependencies(ctx, m)
		if err != nil {
			if started != nil {
				started <- err
				started = nil
				fmt.Fprintln(&r.log, err)
			}
			if !h.awaitDependencies(ctx, m) {
				return
			}
			continue
		}
		err = h.launch(launch, r, m, func() {
			if started != nil {
				started <- nil
				started = nil
			}
		})
		lost := launch.Err() != nil
		release()
		if started != nil {
			started <- err
			started = nil
		}
		if ctx.Err() != nil {
			return
		}
		if lost {
			attempt = 0
			continue
		}
		fmt.Fprintln(&r.log, err)
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond << attempt):
			}
		}
		attempt++
	}
}

func (h *Host) launch(parent context.Context, r *run, m moduleproto.Manifest, ready func()) (err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// Link only the initial attempt, without inheriting the caller's lifetime.
	launch := ctx
	if r.first.IsValid() {
		launch = trace.ContextWithSpanContext(launch, r.first)
		r.first = trace.SpanContext{}
	}
	launch, end := h.hooks.begin(launch, "core.module.launch")
	defer func() {
		if end != nil {
			end(err)
		}
	}()
	bin, err := h.verify(launch, m)
	if err != nil {
		return err
	}
	data := filepath.Join(h.root, m.Name, "data")
	if err = directory(data); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(h.runtime, "m")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	token := rand.Text()
	session := &Session{Manifest: m, Context: ctx}
	peers := make(chan connection)
	published := make(chan struct{})
	server := h.server(session, token, peers, published)
	defer server.Close()
	go server.Serve(listener)

	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = data
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + data, "TARIBOY_MODULE_DATA_DIR=" + data, "TARIBOY_MODULE_SOCKET=" + socket, "TARIBOY_MODULE_TOKEN=" + token}
	if h.hooks.collecting() {
		policy, _ := json.Marshal(h.hooks.ProcessPolicy)
		cmd.Env = append(cmd.Env, "TARIBOY_MODULE_TELEMETRY="+string(policy))
	}
	r.log.rotate(token)
	defer r.log.rotate("")
	cmd.Stdout, cmd.Stderr = &r.log, &r.log
	cmd.WaitDelay = time.Second
	if err = cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); cancel(); close(exited) }()
	defer func() { cancel(); <-exited }()
	startup, stop := context.WithTimeout(launch, 5*time.Second)
	defer stop()
	select {
	case <-ctx.Done():
		return errors.New("module stopped before handshake")
	case <-startup.Done():
		return errors.New("module handshake timed out")
	case conn := <-peers:
		peer := conn.peer
		server.Close()
		defer peer.Close()
		if conn.contract {
			session.Contract, err = conn.fetchContract(h.hooks.outgoing(startup), m)
			if err != nil {
				return fmt.Errorf("module contract: %w", err)
			}
		}
		stop()
		// Establish the first delivery boundary before any caller can see Ready.
		if len(m.Permissions.Subscriptions) > 0 {
			if _, err := h.bus.Replay(ctx, "module:"+m.Name); err != nil {
				return fmt.Errorf("register module cursor: %w", err)
			}
		}
		h.mu.Lock()
		session.Peer = peer
		r.session = session
		h.mu.Unlock()
		close(published)
		if h.hooks.Connected != nil {
			h.hooks.Connected(session)
		}
		payload := map[string]string{"name": m.Name}
		_ = h.bus.Publish("core.module.connected", payload)
		end(nil)
		end = nil
		ready()
		<-peer.Done()
		_ = h.bus.Publish("core.module.disconnected", payload)
		return errors.New("module disconnected")
	}
}

type connection struct {
	peer     *rpckit.Peer
	contract bool
}

func (c connection) fetchContract(ctx context.Context, m moduleproto.Manifest) (moduleproto.Contract, error) {
	var raw json.RawMessage
	if err := c.peer.Call(ctx, moduleproto.ContractMethod, nil, &raw); err != nil {
		return moduleproto.Contract{}, errors.New("cannot retrieve declaration")
	}
	return moduleproto.DecodeContract(m, raw)
}

func (h *Host) server(s *Session, token string, peers chan<- connection, published <-chan struct{}) *http.Server {
	var accepted atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		handshake := moduleproto.HandshakeFromRequest(q)
		if q.URL.Path != "/" || handshake.Validate(s.Manifest, token) != nil || !accepted.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		registry := &rpckit.Registry{}
		if h.hooks.Registry != nil {
			registry = h.hooks.Registry(s)
		}
		if err := rpckit.Register(registry, moduleproto.ProgressMethod, h.progressHandler(s)); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if err := h.callbacks(registry, s, published); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if h.hooks.collecting() {
			q = q.WithContext(rpckit.WithBestEffort(q.Context(), telemetryMethod))
		}
		peer, err := rpckit.Accept(w, q, registry)
		if err != nil {
			return
		}
		defer peer.Close()
		select {
		case peers <- connection{peer, handshake.Contract}:
			<-peer.Done()
		case <-s.Context.Done():
		}
	})
	return &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return s.Context }}
}
