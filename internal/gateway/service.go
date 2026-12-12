package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/internal/modproto"
)

// DefaultServiceTimeout bounds a service call through the end of the body.
const DefaultServiceTimeout = 30 * time.Second

const (
	maxServiceRequestBody  = 16 << 20
	maxServiceResponseBody = 64 << 20
	maxServiceErrorBody    = 64 << 10
)

// CallService invokes a service declared by an active module and decodes its result.
func (g *Gateway) CallService(ctx context.Context, module, name string, in, out any) error {
	if !g.hasService(module, name) {
		return modproto.ModuleUnavailable(module)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode service request: %w", err)
	}
	if len(body) > maxServiceRequestBody {
		return fmt.Errorf("service request exceeds %d bytes", maxServiceRequestBody)
	}
	ctx, cancel := context.WithTimeout(ctx, g.ServiceTimeout)
	defer cancel()
	var responseStarted atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotFirstResponseByte: func() { responseStarted.Store(true) },
	})
	target := "http://" + moduleHost + "/services/" + url.PathEscape(name)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	// A replayable body would let http.Transport retry on a stale connection.
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	setCoreIdentity(req.Header)

	resp, err := g.backend.Do(module, req)
	if err != nil {
		switch {
		case ctx.Err() == context.Canceled:
			return context.Canceled
		case ctx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded):
			return modproto.ModuleUnavailable(module)
		case responseStarted.Load():
			return fmt.Errorf("invalid HTTP response from service %s/%s: %v", module, name, err)
		default:
			return modproto.ModuleUnavailable(module)
		}
	}
	return readServiceResponse(ctx, resp, module, name, out)
}

func (g *Gateway) hasService(module, name string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.active[module]
	return m != nil && slices.ContainsFunc(m.manifest.API.ServiceRoutes, func(r modproto.ServiceRoute) bool {
		return r.Name == name
	})
}

func readServiceResponse(ctx context.Context, resp *http.Response, module, name string, out any) error {
	// Closing the body also interrupts backends whose reads do not observe ctx.
	closeBody := sync.OnceFunc(func() { _ = resp.Body.Close() })
	defer closeBody()
	stopClose := context.AfterFunc(ctx, closeBody)
	defer stopClose()

	if resp.StatusCode < 200 || resp.StatusCode > 599 {
		return fmt.Errorf("invalid service response status %d", resp.StatusCode)
	}
	success := resp.StatusCode < 300
	limit := int64(maxServiceErrorBody)
	if success {
		limit = maxServiceResponseBody
	}
	raw, err := readServiceBody(ctx, resp, limit)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return modproto.ModuleUnavailable(module)
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case err != nil:
		return fmt.Errorf("service %s/%s: %v", module, name, err)
	case success:
		return decodeServiceResult(raw, out)
	default:
		return decodeServiceError(raw, resp.StatusCode)
	}
}

func readServiceBody(ctx context.Context, resp *http.Response, limit int64) ([]byte, error) {
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("service response exceeds %d bytes", limit)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("service response exceeds %d bytes", limit)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return raw, err
}

type serviceEnvelope struct {
	OK     *bool           `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func decodeServiceResult(raw []byte, out any) error {
	var env serviceEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.OK == nil || !*env.OK ||
		len(env.Result) == 0 || bytes.Equal(env.Result, []byte("null")) || len(env.Error) != 0 {
		return errors.New("invalid service success envelope")
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return fmt.Errorf("invalid service result: %v", err)
	}
	return nil
}

func decodeServiceError(raw []byte, status int) error {
	var env serviceEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.OK == nil || *env.OK ||
		len(env.Error) == 0 || len(env.Result) != 0 {
		return errors.New("invalid service error envelope")
	}
	var body struct {
		Code    string         `json:"code"`
		Message *string        `json:"message"`
		Details map[string]any `json:"details"`
	}
	dec := json.NewDecoder(bytes.NewReader(env.Error))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil || body.Code == "" || body.Message == nil {
		return errors.New("invalid service error body")
	}
	return &modproto.ServiceError{Status: status, Code: body.Code, Msg: *body.Message, Data: body.Details}
}
