package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/libs/rpckit/observe"
)

// Telemetry belongs to one authenticated operator and daemon generation.
type Telemetry struct {
	client    http.Client
	url       string
	header    http.Header
	buffer    *observe.Buffer
	tracing   bool
	retired   atomic.Bool
	uploading atomic.Bool
}

var instancePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

func budget(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	return ctx.Err() == nil && (!ok || time.Until(deadline) > time.Second)
}

// DiscoverTelemetry reads policy for a trusted operator client. Admin and
// recovery clients must not call it. Diagnostics never change login state.
func DiscoverTelemetry(ctx context.Context, cl *rpckit.HTTPClient) *Telemetry {
	base, ok := strings.CutSuffix(cl.URL, "/rpc")
	if !ok || cl.Client == nil || !budget(ctx) {
		return nil
	}
	t := &Telemetry{url: base + "/telemetry", client: *cl.Client, header: make(http.Header)}
	t.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	t.client.Jar = nil
	if auth := cl.Header.Get("Authorization"); auth != "" {
		t.header.Set("Authorization", auth)
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.url, nil)
	if err != nil {
		return nil
	}
	req.Header = t.header.Clone()
	res, err := t.client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	var policy struct {
		observe.Policy
		Instance string `json:"instance"`
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &policy) != nil || len(policy.Instance) > 2048 || !instancePattern.MatchString(policy.Instance) {
		return nil
	}
	if policy.Logs {
		switch policy.LogLevel {
		case "DEBUG", "INFO", "WARN", "ERROR":
		default:
			return nil
		}
	}
	t.buffer = observe.New("cli", policy.Policy)
	if t.buffer == nil {
		return nil
	}
	t.tracing = policy.Tracing
	t.header.Set("Content-Type", "application/json")
	t.header.Set("X-Tariboy-Instance", policy.Instance)
	return t
}

// Begin returns a per-call parent and completion hook. A nil receiver is off.
func (t *Telemetry) Begin(ctx context.Context, method string) (context.Context, func(error)) {
	return t.begin(ctx, method, nil)
}

func (t *Telemetry) begin(ctx context.Context, method string, background context.Context) (context.Context, func(error)) {
	ctx = rpckit.WithTraceparent(ctx, "")
	if t == nil || t.retired.Load() {
		return ctx, func(error) {}
	}
	name := "cli.rpc.call"
	switch method {
	case "core.thread.watch", "daemon.stream", "daemon.watch":
		name = "cli.stream.subscribe"
	}
	ctx, end := t.buffer.Begin(ctx, name)
	if t.tracing {
		ctx = rpckit.WithTraceparent(ctx, observe.Parent(ctx))
	}
	return ctx, func(err error) {
		end(err)
		data := t.buffer.Drain()
		if data == nil || t.retired.Load() || !budget(ctx) {
			return
		}
		if background == nil {
			t.submit(ctx, data)
		} else if t.uploading.CompareAndSwap(false, true) {
			// Subscription setup holds the account gate and outlives this call.
			go func() {
				defer t.uploading.Store(false)
				t.submit(background, data)
			}()
		}
	}
}

// Bound the final flush because a one-shot CLI may exit on return.
func (t *Telemetry) submit(ctx context.Context, data []byte) {
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header = t.header.Clone()
	res, err := t.client.Do(req)
	var status int
	if err == nil {
		res.Body.Close()
		status = res.StatusCode
	} else if e, ok := errors.AsType[*HTTPError](err); ok {
		status = e.Status
	}
	switch status {
	case 401, 403, 404, 409:
		t.retired.Store(true)
	}
}
