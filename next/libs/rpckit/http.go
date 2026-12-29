package rpckit

import (
	"errors"
	"io"
	"net/http"
	"strings"
)

// ServeHTTP serves POST requests and WebSocket upgrades after host middleware.
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		p, err := Accept(w, req, r)
		if err == nil {
			<-p.Done()
		}
		return
	}
	if req.Method != "POST" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, req.Body, MaxMessageSize))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	parts, batch, problem := split(data)
	var reply any
	if problem != nil {
		reply = response{Version: "2.0", Error: problem}
	} else {
		ctx := req.Context()
		if parents := req.Header.Values("Traceparent"); len(parents) == 1 {
			ctx = withParent(ctx, parents[0], false)
		}
		reply = replies(r.prepare(ctx, nil, parts), batch)
	}
	if reply == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	b, err := encode(reply)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if !Authorized(req.Context()) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
}
