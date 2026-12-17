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
)

var client = &http.Client{Timeout: 15 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	token, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/v1/")
	var agent, iteration string
	if r.Method != "POST" || r.Host != p.server.Addr || r.Header.Get("Origin") != "" || r.URL.RawPath != "" ||
		p.db.QueryRowContext(r.Context(), "SELECT agent, iteration FROM leases WHERE token=?", token).Scan(&agent, &iteration) != nil {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		http.Error(w, "proxy busy", http.StatusServiceUnavailable)
		return
	}
	if p.failed.Load() {
		http.Error(w, "accounting unavailable", http.StatusServiceUnavailable)
		return
	}
	if p.cfg.AgentBudget > 0 || p.cfg.IterationBudget > 0 {
		// Do not admit concurrent spend against the same budget.
		if _, busy := p.busy.LoadOrStore(agent, true); busy {
			http.Error(w, "budget busy", http.StatusTooManyRequests)
			return
		}
		defer p.busy.Delete(agent)
		if !p.allowed(r.Context(), agent, iteration) {
			http.Error(w, "budget unavailable or exhausted", http.StatusTooManyRequests)
			return
		}
	}
	req := p.upstream(w, r, path)
	if req == nil {
		http.Error(w, "unsupported provider endpoint", http.StatusNotFound)
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "provider unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	var usage counts
	if resp.StatusCode == 200 && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		started, err := stream(w, resp.Body, &usage)
		if !p.record(agent, iteration, usage) || err != nil {
			if started {
				panic(http.ErrAbortHandler)
			}
			http.Error(w, "provider stream failed", http.StatusBadGateway)
		}
		return
	}
	p.forwardJSON(w, resp, agent, iteration)
}

func (p *Proxy) forwardJSON(w http.ResponseWriter, resp *http.Response, agent, iteration string) {
	var usage counts
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	valid := err == nil && len(data) <= maxResponse && usage.observe(data) == nil && resp.StatusCode == 200
	if (valid || usage.in > 0 || usage.out > 0) && !p.record(agent, iteration, usage) {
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
	w.Write(data)
}

const maxResponse = 16 << 20

func (p *Proxy) upstream(w http.ResponseWriter, r *http.Request, path string) *http.Request {
	var base, key string
	switch path {
	case "messages", "messages/count_tokens":
		base, key = p.cfg.AnthropicURL, p.cfg.AnthropicKey
	case "responses", "responses/compact", "chat/completions":
		base, key = p.cfg.OpenAIURL, p.cfg.OpenAIKey
	default:
		return nil
	}
	if key == "" {
		return nil
	}
	var body io.Reader = http.MaxBytesReader(w, r.Body, maxResponse)
	if path == "chat/completions" {
		body = chatBody(body)
		if body == nil {
			return nil
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), "POST", base+"/"+path, body)
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.HasPrefix(path, "messages") {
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
func chatBody(r io.Reader) io.Reader {
	data, err := io.ReadAll(r)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(data, &fields) != nil {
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

func (p *Proxy) record(agent, iteration string, c counts) bool {
	nanos := math.Round((float64(c.in)*p.cfg.InputPerMillion + float64(c.out)*p.cfg.OutputPerMillion) * 1000)
	if nanos >= 1<<63 {
		p.failed.Store(true)
		return false
	}
	_, err := p.db.Exec(`INSERT INTO usage VALUES(?,?,1,?,?,?)
 ON CONFLICT(agent,iteration) DO UPDATE SET requests=requests+1,input=input+excluded.input,output=output+excluded.output,nanos=nanos+excluded.nanos`, agent, iteration, c.in, c.out, int64(nanos))
	if err != nil {
		p.failed.Store(true)
	}
	return err == nil
}

type counts struct{ in, out int64 }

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
	if len(data) > 0 && !bytes.Equal(data, []byte("[DONE]")) {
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
			return true, err
		}
		if err := ctl.Flush(); err != nil {
			return true, err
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
