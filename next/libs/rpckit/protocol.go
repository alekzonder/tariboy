package rpckit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"
)

const (
	// Canceled is a handler's acknowledgment that a long call was canceled.
	Canceled       = -32800
	MaxMessageSize = 1 << 20
	maxConcurrent  = 32
	callTimeout    = 30 * time.Second
)

var (
	ErrTooLarge = errors.New("RPC message too large")
	ErrBusy     = errors.New("RPC capacity exceeded")
	errProtocol = errors.New("invalid RPC response")
)

// Error is safe to disclose to the remote caller. Other handler errors stay private.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func internalError() *Error { return &Error{Code: -32603, Message: "internal error"} }

func invalidParams() *Error { return &Error{Code: -32602, Message: "invalid params"} }

func invalidRequest() *Error { return &Error{Code: -32600, Message: "invalid request"} }

type request struct {
	Traceparent string          `json:"x-tariboy-traceparent,omitempty"`
	APIVersion  string          `json:"x-tariboy-api,omitempty"`
	Version     string          `json:"jsonrpc"`
	ID          json.RawMessage `json:"id,omitempty"`
	Method      string          `json:"method"`
	Params      json.RawMessage `json:"params,omitempty"`
}
type response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func id(n uint64) json.RawMessage { return json.RawMessage(strconv.FormatUint(n, 10)) }

func structured(p []byte) bool { return len(p) > 0 && (p[0] == '{' || p[0] == '[') }

func newRequest(ctx context.Context, method string, params any, key json.RawMessage) (request, error) {
	q := request{Version: "2.0", Method: method, ID: key, Params: json.RawMessage("{}")}
	q.APIVersion = APIVersion(ctx)
	if q.APIVersion != "" && !ValidAPIVersion(q.APIVersion) {
		return q, invalidRequest()
	}
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return q, err
		}
		if !structured(b) {
			return q, invalidParams()
		}
		q.Params = b
	}
	if len(q.Params)+len(method) > MaxMessageSize {
		return q, ErrTooLarge
	}
	return q, nil
}

func encode(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if len(b) > MaxMessageSize {
		if q, ok := v.(request); ok && q.Traceparent != "" {
			q.Traceparent = ""
			return encode(q)
		}
		return nil, ErrTooLarge
	}
	return b, err
}

func (r *Registry) dispatch(ctx context.Context, q request) response {
	ctx, cancel := callContext(ctx, q.Method)
	defer cancel()
	if q.APIVersion != "" {
		ctx = WithAPIVersion(ctx, q.APIVersion)
	}
	v, err := r.invoke(ctx, q)
	res := response{Version: "2.0", ID: q.ID}
	if err == nil {
		res.Result, err = encode(v)
	}
	if err != nil {
		res.Error = internalError()
		if ctx.Value(longCallKey{}) == q.Method && errors.Is(err, context.Canceled) {
			res.Error = &Error{Code: Canceled, Message: "call canceled"}
		} else if e, ok := errors.AsType[*Error](err); ok && e != nil {
			res.Error = e
		}
	}
	return res
}

func (res response) decode(dst any) error {
	if res.Error != nil {
		return res.Error
	}
	if dst == nil {
		return nil
	}
	return json.Unmarshal(res.Result, dst)
}

type fields map[string]json.RawMessage

func parseRequest(f fields) (request, *Error) {
	var q request
	if string(f["jsonrpc"]) != `"2.0"` || f["result"] != nil || f["error"] != nil || string(f["method"]) == "null" || json.Unmarshal(f["method"], &q.Method) != nil {
		return request{ID: json.RawMessage("null")}, invalidRequest()
	}
	q.ID = f["id"]
	if len(q.ID) > 0 {
		c := q.ID[0]
		if c != '"' && c != '-' && (c < '0' || c > '9') && string(q.ID) != "null" {
			return request{ID: json.RawMessage("null")}, invalidRequest()
		}
	}
	if raw, ok := f["x-tariboy-api"]; ok && (json.Unmarshal(raw, &q.APIVersion) != nil || !ValidAPIVersion(q.APIVersion)) {
		return q, invalidRequest()
	}
	q.Params = f["params"]
	if q.Params == nil {
		q.Params = json.RawMessage("{}")
	}
	if !structured(q.Params) {
		return q, invalidParams()
	}
	return q, nil
}

func parseResponse(f fields) (response, error) {
	res := response{ID: f["id"], Result: f["result"]}
	if string(f["jsonrpc"]) != `"2.0"` || res.ID == nil || f["method"] != nil || f["params"] != nil || (res.Result == nil) == (f["error"] == nil) {
		return res, errProtocol
	}
	if raw := f["error"]; raw != nil {
		var e struct {
			Code    *int            `json:"code"`
			Message *string         `json:"message"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Code == nil || e.Message == nil {
			return res, errProtocol
		}
		res.Error = &Error{*e.Code, *e.Message, e.Data}
	}
	return res, nil
}

// Split a frame before starting work so a batch cannot fan out without bound.
func split(data []byte) ([]json.RawMessage, bool, *Error) {
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, false, &Error{Code: -32700, Message: "parse error"}
	}
	data = bytes.TrimSpace(data)
	if data[0] != '[' {
		return []json.RawMessage{data}, false, nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.Token()
	var parts []json.RawMessage
	for d.More() {
		if len(parts) == maxConcurrent {
			return nil, false, invalidRequest()
		}
		var part json.RawMessage
		if d.Decode(&part) != nil {
			return nil, false, invalidRequest()
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, false, invalidRequest()
	}
	return parts, true, nil
}

// prepare parses replies and control notifications synchronously. This ensures
// that cancellation can find a call even before its handler starts.
func (r *Registry) prepare(ctx context.Context, p *Peer, parts []json.RawMessage) []func() response {
	var work []func() response
	for _, part := range parts {
		var f fields
		_ = json.Unmarshal(part, &f)
		if p != nil && f["method"] == nil && (f["result"] != nil || f["error"] != nil) {
			p.receive(f)
			continue
		}
		q, problem := parseRequest(f)
		if problem != nil {
			if q.ID != nil {
				work = append(work, func() response { return response{Version: "2.0", ID: q.ID, Error: problem} })
			}
			continue
		}
		if p == nil {
			work = append(work, func() response { return r.dispatch(ctx, q) })
			continue
		}
		if raw := f["x-tariboy-traceparent"]; len(raw) == 57 {
			_ = json.Unmarshal(raw, &q.Traceparent)
		}
		if q.ID == nil && p.notification(q) {
			continue
		}
		run := p.reserve(q)
		if run == nil {
			return nil
		}
		work = append(work, run)
	}
	return work
}

func replies(work []func() response, batch bool) any {
	var out []response
	for _, run := range work {
		if res := run(); res.ID != nil {
			out = append(out, res)
		}
	}

	if len(out) == 0 {
		return nil
	}
	if !batch {
		return out[0]
	}
	return out
}

type longCallKey struct{}

// WithLongCall delegates timeout policy for one method to the caller.
func WithLongCall(ctx context.Context, method string) context.Context {
	return context.WithValue(ctx, longCallKey{}, method)
}

func callContext(ctx context.Context, method string) (context.Context, context.CancelFunc) {
	if ctx.Value(longCallKey{}) == method {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, callTimeout)
}
