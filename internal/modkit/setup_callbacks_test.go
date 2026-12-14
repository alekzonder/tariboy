package modkit

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Simulate a slow Stores call without waiting out the real SDK timeout.
type slowSetupTransport struct{}

func (slowSetupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	select {
	case <-time.After(callTimeout + time.Second):
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
	var result string
	switch {
	case strings.HasSuffix(req.URL.Path, "/catalog"):
		result = `{"registrations":[]}`
	case strings.HasSuffix(req.URL.Path, "/register"):
		result = `{"name":"tariboy","removed":false}`
	default:
		result = `{"completed":true}`
	}
	return &http.Response{
		StatusCode: 200,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`)),
	}, nil
}

func TestSetupCallDeadlines(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := &Client{http: &http.Client{Transport: slowSetupTransport{}}}
		ctx, cancel := context.WithTimeout(t.Context(), 5*callTimeout)
		defer cancel()
		if _, err := c.SetupCatalog(ctx, false); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("quick read: %v", err)
		}
		if _, err := c.SetupCatalog(ctx, true); err != nil {
			t.Fatal(err)
		}
		if _, err := c.SetupRegister(ctx); err != nil {
			t.Fatal(err)
		}
		if err := c.SetupBuild(ctx, "custom"); err != nil {
			t.Fatal(err)
		}
		short, stop := context.WithTimeout(ctx, time.Second)
		defer stop()
		if err := c.SetupBuild(short, "custom"); !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrComposeCallbackUnknown) {
			t.Fatalf("canceled build: %v", err)
		}
	})
}
