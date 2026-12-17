package gateway

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"
)

// socketBackend sends requests over HTTP to the unix socket of a running
// module.
type socketBackend struct {
	socketOf    func(module string) (string, bool)
	agentSocket func(module string) (string, context.Context, func(), bool)

	mu         sync.Mutex
	transports map[string]*http.Transport // by socket path
}

// NewSocketBackend returns a Backend that sends each request over HTTP to
// the unix socket socketOf returns for the module, resolved at request time.
// It keeps one transport, which reuses connections, per socket path. When
// socketOf reports false, or the socket cannot be dialled, Do returns an
// error, which the gateway answers with 503 module_unavailable. Do does not
// retry. The response body is passed through as the module sent it.
func NewSocketBackend(socketOf func(module string) (string, bool)) Backend {
	return NewDrainingSocketBackend(socketOf, nil)
}

// NewDrainingSocketBackend reserves an agent request on the selected life
// before reading its body. The gateway sets the caller header itself.
func NewDrainingSocketBackend(socketOf func(string) (string, bool), agentSocket func(string) (string, context.Context, func(), bool)) Backend {
	return &socketBackend{socketOf: socketOf, agentSocket: agentSocket, transports: map[string]*http.Transport{}}
}

func (b *socketBackend) Do(module string, r *http.Request) (*http.Response, error) {
	sock, ok := b.socketOf(module)
	if !ok {
		return nil, fmt.Errorf("module %s is not running", module)
	}
	return b.transport(sock).RoundTrip(r)
}

func (b *socketBackend) transport(sock string) *http.Transport {
	b.mu.Lock()
	defer b.mu.Unlock()
	t, ok := b.transports[sock]
	if !ok {
		t = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sock)
			},
			DisableCompression:  true,
			MaxIdleConnsPerHost: 8,
		}
		b.transports[sock] = t
	}
	return t
}

// Use a fresh connection so an idle socket from a previous life cannot be selected.
func (b *socketBackend) doPublic(module string, r *http.Request, current func() bool) (*http.Response, error) {
	sock, ok := b.socketOf(module)
	if !ok {
		return nil, fmt.Errorf("module %s is not running", module)
	}
	transport := http.Transport{
		DisableCompression: true,
		DisableKeepAlives:  true,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			var d net.Dialer
			conn, err := d.DialContext(r.Context(), "unix", sock)
			if err == nil && !current() {
				_ = conn.Close()
				return nil, fmt.Errorf("module %s was replaced", module)
			}
			return conn, err
		},
	}
	return transport.RoundTrip(r)
}
