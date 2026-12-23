package aiproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
)

var client = &http.Client{Timeout: 15 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	token, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/v1/")
	var agent, iteration string
	lease := p.db.From("leases").Select("agent", "iteration").Where(goqu.Ex{"token": token})
	p.audit.Lock()
	if r.Method != "POST" || r.Host != p.server.Addr || r.Header.Get("Origin") != "" || r.URL.RawPath != "" ||
		p.db.scan(r.Context(), lease, &agent, &iteration) != nil {
		p.audit.Unlock()
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	p.inflight[agent]++
	p.audit.Unlock()
	defer func() {
		p.audit.Lock()
		defer p.audit.Unlock()
		p.inflight[agent]--
		if p.inflight[agent] == 0 {
			delete(p.inflight, agent)
		}
	}()
	o := Owner{Agent: agent, Iteration: iteration}
	if agent == "" {
		o = Owner{Thread: iteration}
	}
	c := Call{Owner: o, Started: time.Now(), Status: "busy", Bodies: p.cfg.TranscriptBodies}
	switch path {
	case "messages", "messages/count_tokens":
		c.Provider = "anthropic"
	case "responses", "responses/compact", "chat/completions":
		c.Provider = "openai"
	}
	if c.Provider != "" {
		c.Route = "/v1/" + path
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		p.finalize(r.Context(), token, &c)
		http.Error(w, "proxy busy", http.StatusServiceUnavailable)
		return
	}
	defer p.finalize(r.Context(), token, &c)
	if p.failed.Load() {
		c.Status = "accounting_error"
		http.Error(w, "accounting unavailable", http.StatusServiceUnavailable)
		return
	}
	data, err := c.readRequest(w, r)
	if err != nil {
		c.Status = "rejected"
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if agent != "" && (p.cfg.AgentBudget > 0 || p.cfg.IterationBudget > 0) {
		if _, busy := p.busy.LoadOrStore(agent, true); busy {
			http.Error(w, "budget busy", http.StatusTooManyRequests)
			return
		}
		defer p.busy.Delete(agent)
		if !p.allowed(r.Context(), agent, iteration) {
			c.Status = "budget_block"
			http.Error(w, "budget unavailable or exhausted", http.StatusTooManyRequests)
			return
		}
	}
	req := p.upstream(r, path, data, c.Provider)
	if req == nil {
		c.Status = "rejected"
		http.Error(w, "unsupported provider endpoint", http.StatusNotFound)
		return
	}
	c.Status = "upstream_error"
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "provider unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	c.HTTPStatus = resp.StatusCode
	if resp.StatusCode == 429 {
		c.Status = "rate_limited"
	}
	if resp.StatusCode == 200 && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		p.forwardStream(w, resp.Body, &c)
		return
	}
	p.forwardJSON(w, resp, &c)
}

func (p *Proxy) forwardStream(w http.ResponseWriter, body io.Reader, c *Call) {
	c.Stream = true
	if c.Bodies {
		body = io.TeeReader(body, capture{c})
	}
	var usage counts
	started, err := stream(w, body, &usage)
	if !p.record(c, usage) || err != nil {
		c.Partial = true
		if errors.Is(err, errClient) {
			c.Status = "client_closed"
		}
		if started {
			panic(http.ErrAbortHandler)
		}
		http.Error(w, "provider stream failed", http.StatusBadGateway)
		return
	}
	if !usage.complete || c.Partial {
		c.Partial = true
		c.Status = "incomplete"
		return
	}
	c.Status = "ok"
}

type capture struct{ call *Call }

func (w capture) Write(b []byte) (int, error) {
	c := w.call
	n := min(len(b), maxResponse-len(c.Response))
	c.Response = append(c.Response, b[:n]...)
	if n < len(b) {
		c.Partial = true
	}
	return len(b), nil
}

func (p *Proxy) forwardJSON(w http.ResponseWriter, resp *http.Response, c *Call) {
	var usage counts
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if c.Bodies {
		c.Response = data[:min(len(data), maxResponse)]
	}
	c.Partial = err != nil || len(data) > maxResponse || !json.Valid(data)
	valid := !c.Partial && usage.observe(data) == nil && resp.StatusCode == 200
	if (valid || usage.in > 0 || usage.out > 0) && !p.record(c, usage) {
		http.Error(w, "accounting unavailable", http.StatusServiceUnavailable)
		return
	}
	if !valid {
		status := resp.StatusCode
		if status < 400 {
			status = 502
		}
		http.Error(w, "provider request failed", status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	c.Status = "ok"
	if _, err := w.Write(data); err != nil {
		c.Status = "client_closed"
		c.Partial = true
	}
}

const maxResponse = 16 << 20

func (c *Call) readRequest(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxResponse))
	if c.Bodies {
		c.Request = data
	}
	if err != nil {
		c.Partial = true
		return nil, err
	}
	var request struct{ Model string }
	if json.Unmarshal(data, &request) == nil && len(request.Model) <= 256 && !strings.Contains(request.Model, "://") {
		c.Model = request.Model
	}
	return data, nil
}

func (p *Proxy) upstream(r *http.Request, path string, data []byte, provider string) *http.Request {
	var base, key string
	switch provider {
	case "anthropic":
		base, key = p.cfg.AnthropicURL, p.cfg.AnthropicKey
	case "openai":
		base, key = p.cfg.OpenAIURL, p.cfg.OpenAIKey
	default:
		return nil
	}
	if key == "" {
		return nil
	}
	var body io.Reader = bytes.NewReader(data)
	if path == "chat/completions" {
		body = chatBody(data)
		if body == nil {
			return nil
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", base+"/"+path, body)
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if provider == "anthropic" {
		if r.URL.Query().Get("beta") == "true" {
			req.URL.RawQuery = "beta=true"
		}
		req.Header.Set("X-Api-Key", key)
		req.Header.Set("Anthropic-Version", r.Header.Get("Anthropic-Version"))
		if beta := r.Header.Get("Anthropic-Beta"); beta != "" {
			req.Header.Set("Anthropic-Beta", beta)
		}
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	return req
}

// Streaming chat hides its final counters unless explicitly requested.
func chatBody(data []byte) io.Reader {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil
	}
	if string(fields["stream"]) != "true" {
		return bytes.NewReader(data)
	}
	var options map[string]json.RawMessage
	if raw := fields["stream_options"]; raw != nil && json.Unmarshal(raw, &options) != nil {
		return nil
	}
	if options == nil {
		options = make(map[string]json.RawMessage)
	}
	options["include_usage"] = json.RawMessage("true")
	fields["stream_options"], _ = json.Marshal(options)
	data, _ = json.Marshal(fields)
	return bytes.NewReader(data)
}

func (p *Proxy) allowed(ctx context.Context, agent, iteration string) bool {
	if p.cfg.AgentBudget > 0 {
		u, err := p.Usage(ctx, agent, "")
		if err != nil || u.CostUSD >= p.cfg.AgentBudget {
			return false
		}
	}
	if p.cfg.IterationBudget > 0 {
		u, err := p.Usage(ctx, agent, iteration)
		if err != nil || u.CostUSD >= p.cfg.IterationBudget {
			return false
		}
	}
	return true
}

func (p *Proxy) record(call *Call, c counts) bool {
	nanos := math.Round((float64(c.in)*p.cfg.InputPerMillion + float64(c.out)*p.cfg.OutputPerMillion) * 1000)
	call.Usage = Usage{Requests: 1, InputTokens: c.in, OutputTokens: c.out}
	if nanos >= 1<<63 {
		call.Status = "accounting_error"
		p.failed.Store(true)
		return false
	}
	call.Usage.CostUSD = nanos / 1e9
	_, err := p.db.Insert("usage").Prepared(true).Rows(goqu.Record{
		"agent": call.Owner.Agent, "iteration": call.Owner.key(), "requests": 1,
		"input": c.in, "output": c.out, "nanos": int64(nanos),
	}).OnConflict(goqu.DoUpdate("agent,iteration", goqu.Record{
		"requests": goqu.L("requests + 1"),
		"input":    goqu.L("input + excluded.input"),
		"output":   goqu.L("output + excluded.output"),
		"nanos":    goqu.L("nanos + excluded.nanos"),
	})).Executor().Exec()
	if err != nil {
		call.Status = "accounting_error"
		p.failed.Store(true)
	}
	return err == nil
}

var errClient = errors.New("client closed")

type counts struct {
	in, out  int64
	complete bool
}

type tokens struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	Prompt     int64 `json:"prompt_tokens"`
	Completion int64 `json:"completion_tokens"`
}

func (c *counts) observe(data []byte) error {
	type envelope struct {
		Usage  tokens           `json:"usage"`
		Error  *json.RawMessage `json:"error"`
		Type   string           `json:"type"`
		Status string           `json:"status"`
	}
	var event struct {
		envelope
		Response envelope `json:"response"`
		Message  envelope `json:"message"`
	}
	if err := json.Unmarshal(data, &event); err != nil {
		return err
	}
	// Providers repeat cumulative counters, including across message deltas.
	c.complete = event.Type == "response.completed" || event.Type == "message_stop"
	var failure error
	for _, e := range []envelope{event.envelope, event.Response, event.Message} {
		if e.Error != nil || e.Type == "error" || e.Type == "response.failed" || e.Status == "failed" {
			failure = errors.New("provider failure")
		}
		u := e.Usage
		if min(u.Input, u.Output, u.Prompt, u.Completion) < 0 {
			return errors.New("invalid usage")
		}
		c.in = max(c.in, u.Input, u.Prompt)
		c.out = max(c.out, u.Output, u.Completion)
	}
	return failure
}

func (c *counts) observeEvent(event []byte) error {
	var data []byte
	var failure error
	for line := range bytes.Lines(event) {
		if name, ok := bytes.CutPrefix(line, []byte("event:")); ok {
			switch string(bytes.TrimSpace(name)) {
			case "error", "response.failed":
				failure = errors.New("provider failure")
			}
		}
		if part, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			// bytes.Lines retains the newline SSE inserts between consecutive data fields.
			data = append(data, part...)
		}
	}
	data = bytes.TrimSpace(data)
	if bytes.Equal(data, []byte("[DONE]")) {
		c.complete = true
	} else if len(data) > 0 {
		if err := c.observe(data); err != nil {
			return err
		}
	}
	return failure
}

// Validate each complete event before committing it to the client.
func stream(w http.ResponseWriter, body io.Reader, c *counts) (started bool, err error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, maxResponse)
	ctl := http.NewResponseController(w)
	var event []byte
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(event)+len(line)+1 > maxResponse {
			return started, errors.New("provider event too large")
		}
		if len(line) == 0 && len(event) == 0 {
			continue
		}
		event = append(event, line...)
		event = append(event, '\n')
		if len(line) != 0 {
			continue
		}
		if err := c.observeEvent(event); err != nil {
			return started, err
		}
		if !started {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		ctl.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, err := w.Write(event); err != nil {
			return true, errClient
		}
		if err := ctl.Flush(); err != nil {
			return true, errClient
		}
		// Clients may close as soon as the terminal event is flushed.
		if c.complete {
			return true, nil
		}
		started = true
		event = event[:0]
	}
	if err := scanner.Err(); err != nil {
		return started, err
	}
	if !started || len(event) > 0 {
		return started, io.ErrUnexpectedEOF
	}
	return true, nil
}

func (p *Proxy) finalize(ctx context.Context, token string, c *Call) {
	c.DurationMS = time.Since(c.Started).Milliseconds()
	if ctx.Err() != nil && !(c.Stream && c.Status == "ok") {
		c.Status = "client_closed"
		c.Partial = true
	}
	secrets := []string{token, p.cfg.OpenAIKey, p.cfg.AnthropicKey}
	if containsCredential(c.Model, secrets) {
		c.Model = ""
	}
	if c.Bodies && c.sensitive(secrets) {
		c.Request, c.Response = nil, nil
		c.Bodies = false
		c.Diagnostic = "credential omitted"
	}
	p.audit.Lock()
	defer p.audit.Unlock()
	if p.save(c) != nil {
		p.auditFailed[c.Owner] = true
	}
}

// Inspect string literals even in SSE frames and truncated payloads.
func escapedCredential(data []byte, secrets []string) bool {
	for {
		start := bytes.IndexByte(data, '"')
		if start < 0 {
			return false
		}
		data = data[start:]
		escaped := false
		i := 1
		for i < len(data) && data[i] != '"' {
			if data[i] == '\\' {
				escaped = true
				i++
			}
			i++
		}
		if i >= len(data) {
			return escaped
		}
		if escaped {
			var value string
			if json.Unmarshal(data[:i+1], &value) != nil || containsCredential(value, secrets) {
				return true
			}
		}
		data = data[i+1:]
	}
}

func containsCredential(value string, secrets []string) bool {
	for _, secret := range secrets {
		if secret != "" && strings.Contains(value, secret) {
			return true
		}
	}
	return false
}

func (c Call) sensitive(secrets []string) bool {
	for _, body := range [][]byte{c.Request, c.Response} {
		for _, secret := range secrets {
			if secret != "" && bytes.Contains(body, []byte(secret)) {
				return true
			}
		}
		if bytes.IndexByte(body, '\\') >= 0 {
			for line := range bytes.Lines(body) {
				if escapedCredential(line, secrets) {
					return true
				}
			}
		}
	}
	// Fragments in different events can form a credential only after assembly.
	var h timeline
	h.normalize(&c)
	if containsCredential(c.Answer, secrets) || containsCredential(c.Instructions, secrets) {
		return true
	}
	for _, tool := range append(c.Messages, c.Tools...) {
		if containsCredential(tool.Text, secrets) || containsCredential(tool.ID, secrets) || containsCredential(tool.Name, secrets) {
			return true
		}
	}
	return false
}
