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
	"net/url"
	"strings"
	"time"

	"github.com/doug-martin/goqu/v9"
)

var client = &http.Client{Timeout: 15 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	token, suffix, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok || token == "" || r.Host != p.server.Addr || r.Header.Values("Origin") != nil || r.URL.RawPath != "" || r.URL.IsAbs() || r.URL.EscapedPath() != r.URL.Path {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	var agent, iteration, bindings string
	lease := p.db.From("leases").Select("agent", "iteration", goqu.COALESCE(goqu.C("routes"), "")).Where(goqu.Ex{"token": token})
	p.audit.Lock()
	if p.db.scan(r.Context(), lease, &agent, &iteration, &bindings) != nil {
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
	route, ok := p.resolve(r, bindings, "/"+suffix, &c)
	if ok && c.Route == "/v1/responses" && r.Method == http.MethodGet {
		p.forwardResponsesSocket(w, r, token, route, c, lease.Select(goqu.V(1)))
		return
	}
	obs := p.observe(o, false)
	defer obs.finish(&c)
	defer p.finalize(r.Context(), token, &c, presentedSecrets(r.Header)...)
	if !ok {
		c.Status = "rejected"
		http.Error(w, "unsupported provider endpoint", http.StatusNotFound)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		http.Error(w, "proxy busy", http.StatusServiceUnavailable)
		return
	}
	p.forward(w, r, token, route, bindings == "", &c, obs)
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, token string, route Route, legacy bool, c *Call, obs *observation) {
	if p.failed.Load() {
		c.Status = "accounting_error"
		http.Error(w, "accounting unavailable", http.StatusServiceUnavailable)
		return
	}
	var data []byte
	if route.Provider != "cursor" {
		var err error
		data, err = c.readRequest(w, r)
		if err != nil || r.Header.Get("Content-Encoding") != "" || bytes.Contains(data, []byte(token)) || escapedCredential(data, []string{token}) {
			c.Status = "rejected"
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
	}
	agent := c.Owner.Agent
	if agent != "" && c.Route != "/v1/models" && (p.cfg.AgentBudget > 0 || p.cfg.IterationBudget > 0) {
		if _, busy := p.busy.LoadOrStore(agent, true); busy {
			http.Error(w, "budget busy", http.StatusTooManyRequests)
			return
		}
		defer p.busy.Delete(agent)
		if !p.allowed(r.Context(), agent, c.Owner.Iteration) {
			c.Status = "budget_block"
			http.Error(w, "budget unavailable or exhausted", http.StatusTooManyRequests)
			return
		}
	}
	req := p.upstream(r, route, c.Route, token, data, legacy)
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
	if obs != nil {
		obs.ReadCloser = resp.Body
		resp.Body = obs
	}
	c.HTTPStatus = resp.StatusCode
	switch resp.StatusCode {
	case 401, 403:
		c.Status = "auth_error"
	case 429:
		c.Status = "rate_limited"
		if c.Route == "/v1/messages" && quotaProbe(data) {
			c.Status = "quota_probe"
		}
	}
	if c.Provider == "cursor" {
		forwardConnect(w, resp, c)
		return
	}
	body := bufio.NewReader(resp.Body)
	if c.Route != "/v1/models" && resp.StatusCode == http.StatusOK {
		if route.Provider == "codex" {
			// Codex replays this value to keep requests in the same turn on the same upstream.
			copyHeaders(w.Header(), resp.Header, "X-Codex-Turn-State")
		}
		if isEventStream(resp.Header, c.Route, body) {
			p.forwardStream(w, body, c)
			return
		}
	}
	p.forwardJSON(w, body, c)
}

func isEventStream(header http.Header, route string, body *bufio.Reader) bool {
	if strings.HasPrefix(header.Get("Content-Type"), "text/event-stream") {
		return true
	}
	if route != "/v1/responses" {
		return false
	}
	// Some Responses endpoints send SSE with a JSON content type.
	prefix, _ := body.Peek(6)
	return bytes.HasPrefix(prefix, []byte("event:")) || bytes.HasPrefix(prefix, []byte("data:"))
}

func quotaProbe(data []byte) bool {
	var req struct {
		MaxTokens int `json:"max_tokens"`
		Messages  []struct {
			Role    string
			Content any
		}
	}
	if json.Unmarshal(data, &req) != nil || req.MaxTokens != 1 || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
		return false
	}
	content := req.Messages[0].Content
	if blocks := list(content); len(blocks) == 1 {
		content = obj(blocks[0])["text"]
	}
	return content == "quota"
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

func (p *Proxy) forwardJSON(w http.ResponseWriter, body io.Reader, c *Call) {
	var usage counts
	data, err := io.ReadAll(io.LimitReader(body, maxResponse+1))
	if c.Bodies {
		c.Response = data[:min(len(data), maxResponse)]
	}
	c.Partial = err != nil || len(data) > maxResponse || !json.Valid(data)
	valid := !c.Partial && usage.observe(data) == nil && c.HTTPStatus == 200
	if c.Route != "/v1/models" && (valid || usage.in > 0 || usage.out > 0 || usage.cacheRead > 0 || usage.cacheWrite > 0) && !p.record(c, usage) {
		http.Error(w, "accounting unavailable", http.StatusServiceUnavailable)
		return
	}
	if !valid {
		status := c.HTTPStatus
		// Codex needs a structured error code. Never forward provider diagnostics.
		if !c.Partial && c.Route == "/v1/responses" && (status == 400 || status == 404) {
			var payload struct{ Error struct{ Code string } }
			if json.Unmarshal(data, &payload) == nil && payload.Error.Code == "model_not_found" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"code":"model_not_found","message":"Selected model unavailable."}}`)
				return
			}
		}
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

func (p *Proxy) upstream(r *http.Request, route Route, suffix, token string, data []byte, legacy bool) *http.Request {
	var body io.Reader = bytes.NewReader(data)
	if suffix == "/v1/chat/completions" {
		body = chatBody(data)
		if body == nil {
			return nil
		}
	}
	if route.Provider == "cursor" {
		suffix = strings.TrimPrefix(r.URL.Path, "/"+token)
		body = &guardedStream{ReadCloser: r.Body, token: []byte(token)}
	} else {
		suffix = strings.TrimPrefix(suffix, "/v1")
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, route.BaseURL+suffix, body)
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	copyHeaders(req.Header, r.Header, "Accept", "User-Agent")
	switch route.Provider {
	case "anthropic":
		if r.URL.Query().Get("beta") == "true" {
			req.URL.RawQuery = "beta=true"
		}
		copyHeaders(req.Header, r.Header, "Anthropic-Version", "Anthropic-Beta", "Anthropic-Dangerous-Direct-Browser-Access", "X-App", "X-Stainless-Retry-Count", "X-Stainless-Runtime", "X-Stainless-Runtime-Version", "X-Stainless-Lang", "X-Stainless-Os", "X-Stainless-Arch", "X-Stainless-Package-Version")
	case "codex", "openai":
		copyHeaders(req.Header, r.Header, "OpenAI-Beta", "OpenAI-Organization", "OpenAI-Project")
		if route.Provider == "codex" {
			copyHeaders(req.Header, r.Header, "ChatGPT-Account-Id", "Originator", "Version", "Session_id", "Conversation_id", "X-Codex-Turn-Metadata", "X-Codex-Turn-State", "X-Codex-Beta-Features")
			if suffix == "/models" {
				if v := r.URL.Query().Get("client_version"); v != "" {
					req.URL.RawQuery = "client_version=" + url.QueryEscape(v)
				}
			}
		}
	case "cursor":
		copyHeaders(req.Header, r.Header, "Content-Type", "Content-Encoding", "Connect-Protocol-Version", "Connect-Accept-Encoding", "Connect-Content-Encoding", "Connect-Timeout-Ms", "Grpc-Accept-Encoding", "Grpc-Encoding", "Grpc-Timeout", "Te", "X-Request-Id")
		for key := range r.Header {
			if strings.HasPrefix(key, "X-Cursor-") {
				req.Header[key] = r.Header[key]
			}
		}
	}
	if !p.authorize(r.Header, req.Header, route, legacy) || strings.Contains(req.URL.String(), token) {
		return nil
	}
	for _, values := range req.Header {
		for _, value := range values {
			if strings.Contains(value, token) {
				return nil
			}
		}
	}
	return req
}

func (p *Proxy) authorize(src, dst http.Header, route Route, legacy bool) bool {
	if legacy {
		if route.Provider == "anthropic" {
			dst.Set("X-Api-Key", p.cfg.AnthropicKey)
			return p.cfg.AnthropicKey != ""
		}
		dst.Set("Authorization", "Bearer "+p.cfg.OpenAIKey)
		return p.cfg.OpenAIKey != ""
	}
	if len(src.Values("Authorization")) > 1 || len(src.Values("X-Api-Key")) > 1 {
		return false
	}
	if route.Provider == "anthropic" {
		if src.Get("Authorization") != "" && (route.BaseURL != anthropicURL || src.Get("X-Api-Key") != "") {
			return false
		}
		copyHeaders(dst, src, "X-Api-Key")
	}
	copyHeaders(dst, src, "Authorization")
	return true
}

func copyHeaders(dst, src http.Header, names ...string) {
	for _, name := range names {
		if values := src.Values(name); len(values) > 0 {
			dst[http.CanonicalHeaderKey(name)] = values
		}
	}
}

func presentedSecrets(h http.Header) []string {
	var secrets []string
	for _, name := range []string{"Authorization", "X-Api-Key", "ChatGPT-Account-Id"} {
		for _, value := range h.Values(name) {
			if name == "Authorization" {
				if _, credential, found := strings.Cut(value, " "); found {
					value = strings.TrimSpace(credential)
				}
			}
			if value != "" {
				secrets = append(secrets, value)
			}
		}
	}
	return secrets
}

// Cursor sends a duplex binary stream, so check the boundary between consecutive reads.
type guardedStream struct {
	io.ReadCloser
	token, tail []byte
}

func (s *guardedStream) Read(b []byte) (int, error) {
	n, err := s.ReadCloser.Read(b)
	data := append(s.tail, b[:n]...)
	if bytes.Contains(data, s.token) {
		return 0, errors.New("invalid request body")
	}
	s.tail = append(s.tail[:0], data[max(0, len(data)-len(s.token)+1):]...)
	return n, err
}

type flushedWriter struct{ w http.ResponseWriter }

func (f flushedWriter) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	if err == nil {
		err = http.NewResponseController(f.w).Flush()
	}
	if err != nil {
		return n, errClient
	}
	return n, nil
}

func forwardConnect(w http.ResponseWriter, resp *http.Response, c *Call) {
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		http.Error(w, "provider redirect refused", http.StatusBadGateway)
		return
	}
	c.Stream = true
	copyHeaders(w.Header(), resp.Header, "Content-Type", "Content-Encoding", "Connect-Protocol-Version", "Connect-Content-Encoding", "Connect-Accept-Encoding", "Grpc-Encoding", "Grpc-Status", "Grpc-Message")
	w.WriteHeader(resp.StatusCode)
	if _, err := io.Copy(flushedWriter{w}, resp.Body); err != nil {
		c.Partial = true
		if errors.Is(err, errClient) {
			c.Status = "client_closed"
		}
		panic(http.ErrAbortHandler)
	}
	for key, values := range resp.Trailer {
		w.Header()[http.TrailerPrefix+key] = values
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		c.Status = "ok"
	}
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
	if c.model != "" {
		call.Model = c.model
	}
	cost, priced := p.costMicros(call.Model, c)
	nanos := math.Round(cost * 1000)
	call.Usage = Usage{Requests: 1, InputTokens: c.in, OutputTokens: c.out,
		CacheReadTokens: c.cacheRead, CacheWriteTokens: c.cacheWrite}
	if !priced {
		call.Usage.UnpricedRequests = 1
	}
	if nanos >= 1<<63 {
		call.Status = "accounting_error"
		p.failed.Store(true)
		return false
	}
	call.Usage.CostUSD = nanos / 1e9
	_, err := p.db.Insert("usage").Prepared(true).Rows(goqu.Record{
		"agent": call.Owner.Agent, "iteration": call.Owner.key(), "requests": 1,
		"input": c.in, "output": c.out, "nanos": int64(nanos),
		"cache_read": c.cacheRead, "cache_write": c.cacheWrite, "unpriced": call.Usage.UnpricedRequests,
	}).OnConflict(goqu.DoUpdate("agent,iteration", goqu.Record{
		"requests":    goqu.L("requests + 1"),
		"input":       goqu.L("input + excluded.input"),
		"output":      goqu.L("output + excluded.output"),
		"nanos":       goqu.L("nanos + excluded.nanos"),
		"cache_read":  goqu.L("cache_read + excluded.cache_read"),
		"cache_write": goqu.L("cache_write + excluded.cache_write"),
		"unpriced":    goqu.L("unpriced + excluded.unpriced"),
	})).Executor().Exec()
	if err != nil {
		call.Status = "accounting_error"
		p.failed.Store(true)
	}
	return err == nil
}

var errClient = errors.New("client closed")

type counts struct {
	in, out                         int64
	cacheRead, cacheWrite, included int64
	model                           string
	complete                        bool
}

type tokenDetails struct {
	Cached int64 `json:"cached_tokens"`
}

type tokens struct {
	Input         int64        `json:"input_tokens"`
	Output        int64        `json:"output_tokens"`
	Prompt        int64        `json:"prompt_tokens"`
	Completion    int64        `json:"completion_tokens"`
	InputDetails  tokenDetails `json:"input_tokens_details"`
	PromptDetails tokenDetails `json:"prompt_tokens_details"`
	CacheRead     int64        `json:"cache_read_input_tokens"`
	CacheWrite    int64        `json:"cache_creation_input_tokens"`
}

func (c *counts) observe(data []byte) error {
	type envelope struct {
		Model  string           `json:"model"`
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
		if min(u.Input, u.Output, u.Prompt, u.Completion, u.InputDetails.Cached, u.PromptDetails.Cached, u.CacheRead, u.CacheWrite) < 0 {
			return errors.New("invalid usage")
		}
		if e.Model != "" && len(e.Model) <= 256 && !strings.Contains(e.Model, "://") {
			c.model = e.Model
		}
		c.in = max(c.in, u.Input, u.Prompt)
		c.out = max(c.out, u.Output, u.Completion)
		// OpenAI includes cache hits in input. Anthropic reports separate buckets.
		c.included = max(c.included, u.InputDetails.Cached, u.PromptDetails.Cached)
		c.cacheRead = max(c.cacheRead, c.included, u.CacheRead)
		c.cacheWrite = max(c.cacheWrite, u.CacheWrite)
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

func (p *Proxy) finalize(ctx context.Context, token string, c *Call, presented ...string) {
	c.DurationMS = time.Since(c.Started).Milliseconds()
	if ctx.Err() != nil && !(c.Stream && c.Status == "ok") {
		c.Status = "client_closed"
		c.Partial = true
	}
	secrets := append(presented, token, p.cfg.OpenAIKey, p.cfg.AnthropicKey)
	if containsCredential(c.Route, secrets) {
		c.Route = ""
	}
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
