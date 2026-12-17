package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Backend delivers a request to a running module. The request's URL path is
// the module-side path (such as /commands/<path> or /services/<name>) and its
// identity headers are already set. Do honors the request context: when it is
// done, Do returns.
type Backend interface {
	Do(module string, r *http.Request) (*http.Response, error)
}

// identityPrefix is the canonical prefix of the headers only the daemon sets.
const identityPrefix = "X-Tariboy-"

// queryTokenParam is the query parameter that may carry the daemon's bearer
// token (api.AuthMiddleware accepts it on stream routes).
const queryTokenParam = "token"

// setOperatorIdentity removes the operator's daemon credentials
// (Authorization, Cookie) and every X-Tariboy-* header a client sent, and sets
// the operator identity.
func setOperatorIdentity(h http.Header, principal string) {
	stripCredentials(h)
	h.Set(modproto.HeaderCaller, "operator")
	h.Set(modproto.HeaderPrincipal, principal)
}

// setAgentIdentity is setOperatorIdentity for a call from an agent's tools
// socket. An empty iteration sets no iteration header.
func setAgentIdentity(h http.Header, agent, iteration string) {
	stripCredentials(h)
	h.Set(modproto.HeaderCaller, "agent")
	h.Set(modproto.HeaderPrincipal, "agent:"+agent)
	h.Set(modproto.HeaderAgent, agent)
	if iteration != "" {
		h.Set(modproto.HeaderIteration, iteration)
	}
}

// setServiceIdentity sets the service caller without an operator or agent identity.
func setServiceIdentity(h http.Header, caller string) {
	stripCredentials(h)
	h.Set(modproto.HeaderCaller, caller)
}

// stripCredentials removes Authorization, Cookie and every X-Tariboy-* header.
func stripCredentials(h http.Header) {
	h.Del("Authorization")
	h.Del("Cookie")
	for k := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(k), identityPrefix) {
			delete(h, k)
		}
	}
}

// dropQueryToken removes the token query parameter from u, keeping the rest of
// the query as sent when there is no token.
func dropQueryToken(u *url.URL) {
	q := u.Query()
	if !q.Has(queryTokenParam) {
		return
	}
	q.Del(queryTokenParam)
	u.RawQuery = q.Encode()
}

// withoutQueryToken returns r, or a shallow copy of r without the token query
// parameter. The copy keeps the path values of the matched route.
func withoutQueryToken(r *http.Request) *http.Request {
	if !r.URL.Query().Has(queryTokenParam) {
		return r
	}
	out := r.WithContext(r.Context())
	u := *r.URL
	dropQueryToken(&u)
	out.URL = &u
	return out
}

// backendTransport adapts a Backend to the reverse proxy of one module. The
// response headers normally must arrive within timeout; the body then streams
// without a limit.
type backendTransport struct {
	backend        Backend
	module         string
	timeout        time.Duration
	callerDeadline bool
}

func (t backendTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.callerDeadline {
		return t.backend.Do(t.module, r)
	}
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
	body := &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	if rw, ok := resp.Body.(io.ReadWriteCloser); ok {
		// The body of a 101 Switching Protocols answer is the connection:
		// httputil.ReverseProxy writes the client's stream into it.
		resp.Body = &cancelOnCloseWriter{cancelOnClose: body, w: rw}
		return resp, nil
	}
	resp.Body = body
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

// cancelOnCloseWriter is cancelOnClose for a body that is also written to.
type cancelOnCloseWriter struct {
	*cancelOnClose
	w io.Writer
}

func (b *cancelOnCloseWriter) Write(p []byte) (int, error) { return b.w.Write(p) }
