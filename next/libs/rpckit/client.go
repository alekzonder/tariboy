package rpckit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync/atomic"
)

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// UnixClient routes HTTP and WebSocket requests exclusively to socket.
func UnixClient(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}, CheckRedirect: refuseRedirect}
}

type HTTPClient struct {
	URL    string
	Client *http.Client
	Header http.Header
	next   atomic.Uint64
}

func (c *HTTPClient) Call(ctx context.Context, method string, params, result any) error {
	return c.post(ctx, method, params, result, id(c.next.Add(1)))
}

func (c *HTTPClient) Notify(ctx context.Context, method string, params any) error {
	return c.post(ctx, method, params, nil, nil)
}

func (c *HTTPClient) post(ctx context.Context, method string, params, result any, key json.RawMessage) error {
	q, err := newRequest(ctx, method, params, key)
	if err != nil {
		return err
	}
	b, err := encode(q)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", c.URL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	if c.Header != nil {
		req.Header = c.Header.Clone()
	}
	if parent := outgoingParent(ctx); parent != "" {
		req.Header.Set("Traceparent", parent)
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	// A 307 or 308 could replay a completed write.
	local := *client
	local.CheckRedirect = refuseRedirect
	resp, err := local.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("RPC HTTP status %d", resp.StatusCode)
	}
	if key == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxMessageSize+1))
	if err != nil {
		return err
	}
	if len(data) > MaxMessageSize {
		return ErrTooLarge
	}
	var f fields
	if json.Unmarshal(data, &f) != nil || !bytes.Equal(f["id"], key) {
		return errProtocol
	}
	res, err := parseResponse(f)
	if err != nil {
		return err
	}
	return res.decode(result)
}
