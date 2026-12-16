package modkit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const auditOK = `{"ok":true,"result":{"attempted":true}}`

func TestAuditRedelivery(t *testing.T) {
	t.Parallel()
	want := modproto.RedeliveryAuditRequest{IterationID: "it-1", Subject: " T-1 ", Failures: 1, PauseS: 901, LastStatus: "timeout"}
	for _, tc := range []struct {
		name   string
		status int
		reply  string
	}{
		{"success", 200, auditOK + "\n"},
		{"wrong status", 201, auditOK},
		{"failure", 503, `{"ok":false,"error":{"message":"private-marker"}}`},
		{"redirect", 307, "/private-marker"},
		{"trailing", 200, auditOK + "{}"},
		{"missing", 200, `{"ok":true,"result":{}}`},
		{"false", 200, `{"ok":true,"result":{"attempted":false}}`},
		{"wrong type", 200, `{"ok":true,"result":{"attempted":"true"}}`},
		{"duplicate", 200, `{"ok":true,"result":{"attempted":false,"attempted":true}}`},
		{"conflict", 200, `{"ok":true,"error":{},"result":{"attempted":true}}`},
		{"failed", 200, `{"ok":false,"result":{"attempted":true}}`},
		{"oversize", 200, auditOK + strings.Repeat(" ", 64<<10)},
		{"truncated", 200, auditOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			client := NewClient(serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var got modproto.RedeliveryAuditRequest
				if r.Method != "POST" || r.RequestURI != modproto.APIPrefix+"agents/worker/audit/redelivery" ||
					r.Header.Get("Authorization") != "Bearer private-marker" || json.NewDecoder(r.Body).Decode(&got) != nil || got != want {
					t.Error("wrong request or followed redirect")
				}
				if tc.status == 307 {
					w.Header().Set("Location", tc.reply)
				}
				if tc.name == "truncated" {
					w.Header().Set("Content-Length", "1000")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.reply)
			})), "private-marker")
			err := client.AuditRedelivery(t.Context(), "worker", want)
			if (err == nil) != (tc.name == "success") || calls.Load() != 1 || err != nil && strings.Contains(err.Error(), "private-marker") {
				t.Fatal("wrong acknowledgement, exposed diagnostics or retried")
			}
		})
	}
	client := NewClient(filepath.Join(t.TempDir(), "private-marker"), "test")
	if err := client.AuditRedelivery(t.Context(), "worker", want); err == nil || strings.Contains(err.Error(), "private-marker") {
		t.Fatal("missing or unsafe connection error")
	}
}

func TestAuditRedeliveryDeadline(t *testing.T) {
	t.Parallel()
	for _, limit := range []time.Duration{time.Second, time.Minute} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			var body operationBody
			client := operationClient(func(r *http.Request) (*http.Response, error) {
				body.hold(r, auditOK)
				return &http.Response{StatusCode: 200, Body: &body}, nil
			})
			start := time.Now()
			err := client.AuditRedelivery(ctx, "worker", modproto.RedeliveryAuditRequest{})
			if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != min(limit, 2*time.Second) || body.closes != 1 {
				t.Fatal("deadline or cleanup lost")
			}
		})
	}
}
