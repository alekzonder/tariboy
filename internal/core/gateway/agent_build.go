package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
)

// Only the host's supervised Stores provider can wait for an agent build
// without an execution deadline. Keep both socket transfers bounded.
func (g *Gateway) serveStoreBuild(w http.ResponseWriter, r *http.Request, life context.Context, proxy *httputil.ReverseProxy) {
	ctrl := http.NewResponseController(w)
	deadline := time.Now().Add(g.AgentTimeout)
	_ = ctrl.SetReadDeadline(deadline)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	upload := time.NewTimer(time.Until(deadline))
	defer upload.Stop()
	responding := make(chan struct{}, 1)
	stop, done := make(chan struct{}), make(chan struct{})
	defer func() { close(stop); <-done }()
	go func() {
		defer close(done)
		if buildInterrupted(ctx, life, upload.C, responding, stop, g.AgentTimeout) {
			cancel()
			_ = ctrl.SetReadDeadline(time.Now())
			_ = ctrl.SetWriteDeadline(time.Now())
		}
	}()

	startReply := func() {
		_ = ctrl.SetWriteDeadline(time.Now().Add(g.AgentTimeout))
		// Do not undo a concurrent interruption of a blocked write.
		if ctx.Err() != nil {
			_ = ctrl.SetWriteDeadline(time.Now())
		}
	}
	fail := proxy.ErrorHandler
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		startReply()
		fail(w, r, err)
	}

	body, err := readBuildUpload(w, r)
	if _, large := errors.AsType[*http.MaxBytesError](err); large {
		startReply()
		api.WriteErr(w, http.StatusRequestEntityTooLarge, "too_large", "request body exceeds the size limit")
		_ = ctrl.Flush()
		return
	}
	if !time.Now().Before(deadline) {
		err = context.DeadlineExceeded
	}
	if err = errors.Join(err, ctx.Err(), life.Err()); err != nil {
		proxy.ErrorHandler(w, r, err)
		_ = ctrl.Flush()
		return
	}
	_ = ctrl.SetReadDeadline(time.Time{})
	// Hand the remaining upload budget to the socket. WroteRequest can
	// fire before the final buffered flush. Only writes need this deadline.
	r = r.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			if err := info.Conn.SetWriteDeadline(deadline); err != nil {
				cancel()
				return
			}
			upload.Stop()
		},
		GotFirstResponseByte: func() { responding <- struct{}{} },
	}))
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.GetBody = nil
	r.TransferEncoding = nil
	r.Header = r.Header.Clone()
	r.Header.Del("Expect")
	proxy.ModifyResponse = func(*http.Response) error {
		startReply()
		return nil
	}
	proxy.ServeHTTP(w, r)
	_ = ctrl.Flush()
}

// A partial upload can already contain valid JSON. Buffer the complete,
// limited request before allowing a build to start.
func readBuildUpload(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	const limit = 1 << 20
	if r.ContentLength > limit {
		return nil, &http.MaxBytesError{Limit: limit}
	}
	return io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
}

// Withdrawal gives an accepted build one grace period, including any
// remaining upload or reply. The earlier deadline always wins.
func buildInterrupted(ctx, life context.Context, upload <-chan time.Time, responding, stop <-chan struct{}, timeout time.Duration) bool {
	withdrawn := life.Done()
	var drain, reply <-chan time.Time
	for {
		select {
		case <-stop:
			return false
		case <-ctx.Done():
			return true
		case <-withdrawn:
			withdrawn = nil
			drain = time.After(timeout)
		case <-responding:
			reply = time.After(timeout)
		case <-upload:
			return true
		case <-drain:
			return true
		case <-reply:
			return true
		}
	}
}
