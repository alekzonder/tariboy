package modulehost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/alekzonder/tariboy/internal/core/mail"
)

// Client is the daemon-side HTTP/JSON client of one module's unix socket.
type Client struct {
	http *http.Client
	base string
}

// NewClient dials the module over its unix socket. The base URL host is a fixed
// placeholder; the transport ignores it and dials socketPath.
func NewClient(socketPath string) *Client {
	return &Client{
		base: "http://module",
		http: &http.Client{
			Timeout: 2 * time.Second,
			// Every call dials its own connection and closes it after the
			// answer: callers build a Client per call, and an idle
			// connection kept in a throwaway transport would never close.
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", socketPath)
				},
			},
		},
	}
}

// Health is a liveness probe; any error or non-2xx is a failure.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("module /health returned %d", resp.StatusCode)
	}
	return nil
}

// ActionError is a non-2xx response from a module's /action, carrying the
// module's status and its "error" code so the daemon maps it to a clean error.
type ActionError struct {
	Status int
	Code   string
}

func (e *ActionError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("module action failed (%d): %s", e.Status, e.Code)
	}
	return fmt.Sprintf("module action failed (%d)", e.Status)
}

// NewClientWithTimeout is NewClient with an explicit per-request timeout (create
// chat may hit a slow upstream, so callers use a longer bound than the 2s default).
func NewClientWithTimeout(socketPath string, timeout time.Duration) *Client {
	c := NewClient(socketPath)
	c.http.Timeout = timeout
	return c
}

// Routes GETs the module's /routes (messenger: current chat->channel bindings).
func (c *Client) Routes(ctx context.Context) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/routes", nil)
	if err != nil {
		return nil, err
	}
	return c.doJSON(req)
}

// Action POSTs a body to the module's /action and returns the parsed response.
// A non-2xx is returned as *ActionError (with the parsed "error" code).
func (c *Client) Action(ctx context.Context, body map[string]any) (map[string]any, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/action", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.doJSON(req)
}

func (c *Client) doJSON(req *http.Request) (map[string]any, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out) // best effort: keep the zero value of an unparsable error body
	}
	if resp.StatusCode/100 != 2 {
		code := ""
		if out != nil {
			code, _ = out["error"].(string)
		}
		return out, &ActionError{Status: resp.StatusCode, Code: code}
	}
	return out, nil
}

// maxHookErrorBody bounds how much of a failed hook answer is read for the
// error text.
const maxHookErrorBody = 4 << 10

// maxHookAnswer bounds the answer of a hook the core reads: a fixed 16 MiB,
// far above any answer a hook gives today. A larger answer is an error.
const maxHookAnswer = 16 << 20

// Hook POSTs in as JSON to the module's /hooks/<name>. The answer is the API
// envelope {"ok":true,"result":...}; its result is decoded into out (nil
// skips the decode). A non-2xx answer is an error carrying the module's
// message; an answer larger than maxHookAnswer is an error. Only ctx bounds
// the call: the client's default timeout does not apply, because a hook may
// take up to its own limit.
func (c *Client) Hook(ctx context.Context, name string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/hooks/"+name, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: c.http.Transport}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxHookErrorBody))
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := string(bytes.TrimSpace(raw))
		if json.Unmarshal(raw, &envelope) == nil && envelope.Error.Message != "" {
			msg = envelope.Error.Code + ": " + envelope.Error.Message
		}
		return fmt.Errorf("module hook %s returned %d: %s", name, resp.StatusCode, msg)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHookAnswer+1))
	if err != nil {
		return fmt.Errorf("module hook %s answer: %w", name, err)
	}
	if len(raw) > maxHookAnswer {
		return fmt.Errorf("module hook %s answer is larger than %d bytes", name, maxHookAnswer)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("module hook %s answer: %w", name, err)
	}
	if len(envelope.Result) == 0 {
		return nil
	}
	return json.Unmarshal(envelope.Result, out)
}

// Deliver POSTs {letter} to the module's /deliver (mail-sink). A non-2xx is
// an error, so the drainer leaves the letter open for the next attempt.
func (c *Client) Deliver(ctx context.Context, letter mail.Letter) error {
	return c.deliver(ctx, letter, false)
}

// Only module address delivery requires a complete response from /deliver
// itself. Keep the existing mail-sink redirect and body handling.
func (c *Client) deliver(ctx context.Context, letter mail.Letter, direct bool) error {
	body, err := json.Marshal(map[string]any{"letter": letter})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/deliver", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.http
	if direct {
		client = &http.Client{Transport: c.http.Transport, Timeout: c.http.Timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); direct && err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("module /deliver returned %d", resp.StatusCode)
	}
	return nil
}
