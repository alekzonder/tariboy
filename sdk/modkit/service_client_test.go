package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

type readTransport func(*http.Request) (*http.Response, error)

func (f readTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func readClient(t *testing.T, path string, response *http.Response) *Client {
	t.Helper()
	calls := 0
	t.Cleanup(func() {
		if calls != 1 {
			t.Errorf("got %d attempts, want one", calls)
		}
	})
	c := NewClient("", "test-token")
	c.http.Transport = readTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		defer req.Body.Close()
		if req.Method != "POST" || req.URL.RequestURI() != modproto.APIPrefix+path || req.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("wrong request %s %s or missing authentication", req.Method, req.URL)
		}
		if strings.HasPrefix(path, "modules/") {
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) <= 30*time.Second || time.Until(deadline) > 35*time.Second {
				t.Error("service must allow five seconds beyond gateway timeout")
			}
		}
		if response == nil {
			return nil, io.EOF
		}
		return response, nil
	})
	return c
}

func readReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1}
}

func TestServiceClient(t *testing.T) {
	t.Parallel()
	const path = "modules/tasks/services/metrics.snapshot"
	const ok = `{"ok":true,"result":{"count":9007199254740993}}`
	const outage = `{"ok":false,"error":{"code":"module_unavailable","message":"down","details":{"id":9007199254740993}}}`
	type answer struct {
		Count int64 `json:"count"`
	}
	call := func(ctx context.Context, c *Client, out *answer) error {
		return c.CallService(ctx, "tasks", "metrics.snapshot", struct{}{}, out)
	}
	var out answer
	if err := call(t.Context(), readClient(t, path, readReply(200, ok)), &out); err != nil || out.Count != 9007199254740993 {
		t.Fatalf("answer=%+v err=%v", out, err)
	}
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		fallback bool
	}{
		{"outage", 503, outage, true},
		{"other status", 500, outage, false},
		{"core unavailable", 503, strings.Replace(outage, "module_unavailable", "unavailable", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := call(t.Context(), readClient(t, path, readReply(tc.status, tc.body)), new(answer))
			var typed *modproto.ServiceError
			if !errors.As(err, &typed) || typed.Status != tc.status || typed.Msg != "down" || typed.Data["id"] != json.Number("9007199254740993") || modproto.IsModuleUnavailable(err) != tc.fallback {
				t.Fatalf("unexpected error %#v", err)
			}
		})
	}
	redirect := readReply(307, "")
	redirect.Header = http.Header{"Location": {"http://core/other"}}
	large := readReply(200, ok)
	large.ContentLength = modproto.MaxServiceResponseBody + 1
	cut := func(status int, body string) *http.Response {
		r := readReply(status, body)
		r.Body = io.NopCloser(io.MultiReader(r.Body, iotest.ErrReader(io.ErrUnexpectedEOF)))
		return r
	}
	for name, resp := range map[string]*http.Response{
		"core unreachable": nil,
		"redirect":         redirect,
		"partial success":  readReply(206, ok),
		"malformed":        readReply(200, `{"result":{}}`),
		"null result":      readReply(200, `{"ok":true,"result":null}`),
		"duplicate ok":     readReply(200, `{"ok":false,"ok":true,"result":{}}`),
		"duplicate result": readReply(200, `{"ok":true,"result":{"count":12},"result":{}}`),
		"trailing":         readReply(200, ok+" {}"),
		"cut success":      cut(200, ok),
		"cut outage":       cut(503, outage),
		"malformed outage": readReply(503, outage+" {}"),
		"invalid UTF-8":    readReply(503, strings.Replace(outage, "down", "d\xffwn", 1)),
		"ambiguous outage": readReply(503, strings.Replace(outage, `"ok":false`, `"ok":true,"ok":false`, 1)),
		"ambiguous code":   readReply(503, strings.Replace(outage, `"code":`, `"code":"internal","code":`, 1)),
		"large error":      readReply(503, outage+strings.Repeat(" ", modproto.MaxServiceErrorBody)),
		"large success":    large,
	} {
		t.Run(name, func(t *testing.T) {
			err := call(t.Context(), readClient(t, path, resp), new(answer))
			var typed *modproto.ServiceError
			if err == nil || errors.As(err, &typed) || modproto.IsModuleUnavailable(err) {
				t.Fatalf("expected transport or protocol error, got %#v", err)
			}
		})
	}
	c := NewClient("", "")
	c.http.Transport = readTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, nil })
	for _, bad := range []string{"", "..", "a/b", "a?b", "a#b", "%2f"} {
		if c.CallService(t.Context(), bad, "metrics.snapshot", struct{}{}, new(answer)) == nil || c.CallService(t.Context(), "tasks", bad, struct{}{}, new(answer)) == nil {
			t.Errorf("accepted path component %q", bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := call(ctx, c, new(answer)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
