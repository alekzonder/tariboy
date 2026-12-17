package gateway

import (
	"fmt"
	"io"
	"net/http"
	"sync"
)

// NewHandlerBackend returns a Backend that serves every request in process
// with the http.Handler handlers returns for the module; a module it does not
// know is not running. The response streams: Do returns once the handler has
// written its headers, and the body carries what the handler writes after.
// Tests use it in place of the unix socket of a module process.
func NewHandlerBackend(handlers func(module string) (http.Handler, bool)) Backend {
	return handlerBackend{handlers: handlers}
}

type handlerBackend struct {
	handlers func(module string) (http.Handler, bool)
}

func (b handlerBackend) Do(module string, r *http.Request) (*http.Response, error) {
	return b.doPublic(module, r, nil)
}

func (b handlerBackend) doPublic(module string, r *http.Request, current func() bool) (*http.Response, error) {
	h, ok := b.handlers(module)
	if !ok || current != nil && !current() {
		return nil, fmt.Errorf("module %s is not running", module)
	}
	pr, pw := io.Pipe()
	w := &pipeResponseWriter{header: http.Header{}, body: pw, ready: make(chan struct{})}
	if r.Body == nil {
		r = r.WithContext(r.Context())
		r.Body = http.NoBody
	}
	go func() {
		defer func() {
			w.WriteHeader(http.StatusOK)
			_ = pw.Close()
		}()
		h.ServeHTTP(w, r)
	}()
	select {
	case <-w.ready:
		return &http.Response{
			Status: http.StatusText(w.status), StatusCode: w.status, Header: w.sent,
			Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Body: pr, ContentLength: -1, Request: r,
		}, nil
	case <-r.Context().Done():
		_ = pr.CloseWithError(r.Context().Err())
		return nil, r.Context().Err()
	}
}

// pipeResponseWriter hands the headers over once and streams the body into a
// pipe.
type pipeResponseWriter struct {
	header http.Header
	sent   http.Header
	status int
	body   *io.PipeWriter
	once   sync.Once
	ready  chan struct{}
}

func (w *pipeResponseWriter) Header() http.Header { return w.header }

func (w *pipeResponseWriter) WriteHeader(status int) {
	w.once.Do(func() {
		w.status, w.sent = status, w.header.Clone()
		close(w.ready)
	})
}

func (w *pipeResponseWriter) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

func (w *pipeResponseWriter) Flush() { w.WriteHeader(http.StatusOK) }
