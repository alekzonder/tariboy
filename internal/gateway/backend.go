package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// Backend delivers a request to a running module. The request's URL path is
// the module-side path (/commands/<path> or the raw route path) and its
// identity headers are already set. Do honors the request context: when it is
// done, Do returns.
type Backend interface {
	Do(module string, r *http.Request) (*http.Response, error)
}

// identityPrefix is the canonical prefix of the headers only the daemon sets.
const identityPrefix = "X-Tariboy-"

// setOperatorIdentity removes every X-Tariboy-* header a client sent and sets
// the operator identity.
func setOperatorIdentity(h http.Header, principal string) {
	for k := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), identityPrefix) {
			delete(h, k)
		}
	}
	h.Set(modproto.HeaderCaller, "operator")
	h.Set(modproto.HeaderPrincipal, principal)
}

// backendTransport adapts a Backend to the reverse proxy of one module. The
// response headers must arrive within timeout; the body then streams without
// a limit.
type backendTransport struct {
	backend Backend
	module  string
	timeout time.Duration
}

func (t backendTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(r.Context())
	timer := time.AfterFunc(t.timeout, cancel)
	resp, err := t.backend.Do(t.module, r.WithContext(ctx))
	if !timer.Stop() {
		if err == nil {
			_ = resp.Body.Close()
		}
		cancel()
		return nil, fmt.Errorf("module %s did not answer within %s", t.module, t.timeout)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

// cancelOnClose releases the request context when the response body closes.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

func (b *cancelOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.cancel)
	return err
}
