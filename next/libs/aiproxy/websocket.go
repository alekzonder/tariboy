package aiproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/doug-martin/goqu/v9"
)

func (p *Proxy) forwardResponsesSocket(w http.ResponseWriter, r *http.Request, token string, route Route, call Call, lease *goqu.SelectDataset) {
	ctx := r.Context()
	p.audit.Lock()
	if ctx.Err() != nil {
		p.audit.Unlock()
		return
	}
	p.sockets.Add(1)
	p.audit.Unlock()
	defer p.sockets.Done()
	select {
	case p.socketSlots <- struct{}{}:
		defer func() { <-p.socketSlots }()
	default:
		http.Error(w, "proxy busy", http.StatusServiceUnavailable)
		return
	}
	req := p.upstream(r, route, call.Route, token, nil, false)
	if req == nil {
		http.Error(w, "unsupported provider endpoint", http.StatusNotFound)
		return
	}
	hctx, stop := context.WithTimeout(ctx, 10*time.Second)
	upstream, reply, err := websocket.Dial(hctx, req.URL.String(), &websocket.DialOptions{HTTPClient: client, HTTPHeader: req.Header})
	stop()
	if err != nil {
		status := http.StatusBadGateway
		if reply != nil {
			switch reply.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
				status = reply.StatusCode
			case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUpgradeRequired, http.StatusNotImplemented:
				status = http.StatusUpgradeRequired
			}
		}
		http.Error(w, "provider WebSocket unavailable", status)
		return
	}
	defer upstream.CloseNow()
	copyHeaders(w.Header(), reply.Header, "X-Codex-Turn-State")
	downstream, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer downstream.CloseNow()
	socket := responsesSocket{p: p, template: call, token: token, lease: lease, secrets: presentedSecrets(r.Header)}
	socket.relay(ctx, downstream, upstream)
}

type responsesSocket struct {
	p        *Proxy
	template Call
	token    string
	lease    *goqu.SelectDataset
	secrets  []string
	active   *Call
	obs      *observation
	usage    counts
	deadline <-chan time.Time
}

func socketMessages(ctx context.Context, conn *websocket.Conn) <-chan []byte {
	conn.SetReadLimit(maxResponse)
	messages := make(chan []byte)
	go func() {
		defer close(messages)
		for {
			kind, data, err := conn.Read(ctx)
			if err != nil || kind != websocket.MessageText {
				return
			}
			select {
			case messages <- data:
			case <-ctx.Done():
				return
			}
		}
	}()
	return messages
}

func writeSocket(ctx context.Context, conn *websocket.Conn, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}

func (s *responsesSocket) relay(ctx context.Context, downstream, upstream *websocket.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.finish(ctx, "incomplete")
	requests, responses := socketMessages(ctx, downstream), socketMessages(ctx, upstream)
	for {
		select {
		case data, open := <-requests:
			if !open {
				s.clientClosed(ctx)
				return
			}
			if !s.request(ctx, data) || writeSocket(ctx, upstream, data) != nil {
				return
			}
		case data, open := <-responses:
			if !open || !s.response(ctx, data) {
				return
			}
			if writeSocket(ctx, downstream, data) != nil {
				s.clientClosed(ctx)
				return
			}
		case <-s.deadline:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (s *responsesSocket) request(ctx context.Context, data []byte) bool {
	var msg struct{ Type, Model string }
	var exists int
	p := s.p
	if p.failed.Load() || p.db.scan(ctx, s.lease, &exists) != nil ||
		bytes.Contains(data, []byte(s.token)) || escapedCredential(data, []string{s.token}) || json.Unmarshal(data, &msg) != nil {
		return false
	}
	switch msg.Type {
	case "response.create":
		if s.active != nil || !s.begin(ctx, msg.Model, data) {
			return false
		}
	case "response.steer", "response.cancel":
		return s.active != nil
	case "response.processed":
	default:
		return false
	}
	return true
}

func (s *responsesSocket) begin(ctx context.Context, model string, data []byte) bool {
	p := s.p
	select {
	case p.slots <- struct{}{}:
	default:
		return false
	}
	agent := s.template.Owner.Agent
	if agent != "" && (p.cfg.AgentBudget > 0 || p.cfg.IterationBudget > 0) {
		if _, busy := p.busy.LoadOrStore(agent, true); busy {
			<-p.slots
			return false
		}
		if !p.allowed(ctx, agent, s.template.Owner.Iteration) {
			p.busy.Delete(agent)
			<-p.slots
			return false
		}
	}
	call := s.template
	call.Started, call.Stream, call.HTTPStatus = time.Now(), true, http.StatusSwitchingProtocols
	if len(model) <= 256 && !strings.Contains(model, "://") {
		call.Model = model
	}
	if call.Bodies {
		call.Request = data
	}
	s.obs = p.observe(call.Owner, true)
	s.active, s.deadline = &call, time.After(client.Timeout)
	return true
}

func (s *responsesSocket) response(ctx context.Context, data []byte) bool {
	if s.active == nil {
		return json.Valid(data)
	}
	s.obs.received(len(data))
	if s.active.Bodies {
		w := capture{s.active}
		w.Write([]byte("data: "))
		w.Write(data)
		w.Write([]byte("\n\n"))
	}
	if err := s.usage.observe(data); err != nil {
		return s.finish(ctx, "upstream_error")
	}
	if s.usage.complete {
		return s.finish(ctx, "ok")
	}
	var event struct{ Type string }
	_ = json.Unmarshal(data, &event)
	if event.Type == "response.cancelled" {
		return s.clientClosed(ctx)
	}
	if event.Type == "response.incomplete" {
		return s.finish(ctx, "incomplete")
	}
	return true
}

// Keep incomplete in the audit even when the client canceled the turn.
func (s *responsesSocket) clientClosed(ctx context.Context) bool {
	if s.obs != nil {
		s.obs.canceled = true
	}
	return s.finish(ctx, "incomplete")
}

func (s *responsesSocket) finish(ctx context.Context, status string) bool {
	if s.active == nil {
		return true
	}
	call, p := s.active, s.p
	call.Status = status
	call.Partial = call.Partial || status == "incomplete"
	s.active, s.deadline = nil, nil
	ok := true
	if status == "ok" || s.usage.in > 0 || s.usage.out > 0 || s.usage.cacheRead > 0 || s.usage.cacheWrite > 0 {
		ok = p.record(call, s.usage)
	}
	s.usage = counts{}
	p.finalize(ctx, s.token, call, s.secrets...)
	s.obs.finish(call)
	s.obs = nil
	if agent := call.Owner.Agent; agent != "" && (p.cfg.AgentBudget > 0 || p.cfg.IterationBudget > 0) {
		p.busy.Delete(agent)
	}
	<-p.slots
	return ok
}
