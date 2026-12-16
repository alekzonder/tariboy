package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Put a test proxy between the host and the unmodified executable. Forward
// the whole delivery, then deliberately truncate only its acknowledgement.
type deliveryProxy struct {
	interrupt atomic.Bool
	mu        sync.Mutex
	history   []string
	pid       int
}

func (p *deliveryProxy) snapshot() ([]string, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.history), p.pid
}

func (p *deliveryProxy) Start(spec modulehost.SpawnSpec, w io.Writer) (modulehost.ProcHandle, error) {
	ln, err := net.Listen("unix", spec.Socket)
	if err != nil {
		return nil, err
	}
	childSocket := filepath.Join(filepath.Dir(spec.Socket), "real.sock")
	spec.Env = append(spec.Env, modproto.ModuleSocketEnv+"="+childSocket)
	child, err := modulehost.NewExecRunner().Start(spec, w)
	if err != nil {
		ln.Close()
		return nil, err
	}
	client := unixClient(childSocket)
	proxy := &httputil.ReverseProxy{Transport: client.Transport, Rewrite: func(r *httputil.ProxyRequest) {
		r.Out.URL.Scheme, r.Out.URL.Host = "http", "unix"
	}}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/deliver" {
			proxy.ServeHTTP(w, r)
			return
		}
		var delivery modproto.DeliverRequest
		raw, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(raw, &delivery) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		response := httptest.NewRecorder()
		proxy.ServeHTTP(response, r)
		p.mu.Lock()
		p.history = append(p.history, fmt.Sprintf("%d:%d", delivery.Letter.Seq, response.Code))
		p.pid = child.Pid()
		p.mu.Unlock()
		if p.interrupt.Load() {
			w.Header().Set("Content-Length", "9")
			w.WriteHeader(response.Code)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(response.Body.Bytes())
	})}
	done := make(chan struct{})
	go func() { _ = server.Serve(ln) }()
	go func() {
		defer close(done)
		<-child.Done()
		_ = server.Close()
		client.CloseIdleConnections()
	}()
	return proxiedTaskChild{child, done}, nil
}

// Join the proxy shutdown before reusing the host socket.
type proxiedTaskChild struct {
	modulehost.ProcHandle
	done <-chan struct{}
}

func (c proxiedTaskChild) Done() <-chan struct{} { return c.done }
