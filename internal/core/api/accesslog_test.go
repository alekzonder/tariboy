package api

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// Every request goes to the access log; the application log gets only slow or
// failed requests, so polling does not flood tariboyd.log.
func TestAccessLogSplitsRequestsFromApplicationLog(t *testing.T) {
	synctest.Test(t, testAccessLogSplitsRequestsFromApplicationLog)
}

func testAccessLogSplitsRequestsFromApplicationLog(t *testing.T) {
	reg := dispatch.New()
	_ = reg.Register(dispatch.Command{
		Path: "fast", Summary: "fast",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/fast"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) { return 1, nil },
	})
	_ = reg.Register(dispatch.Command{
		Path: "slow", Summary: "slow",
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/slow"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			// Advances the synctest bubble's fake clock past slowRequest; no real wait.
			time.Sleep(30 * time.Millisecond)
			return 1, nil
		},
	})
	old := slowRequest
	slowRequest = 20 * time.Millisecond
	defer func() { slowRequest = old }()

	var app, access bytes.Buffer
	srv := NewServer(reg, &dispatch.Ctx{Version: "test", Log: slog.New(slog.NewTextHandler(&app, nil))})
	srv.SetAccessLog(slog.New(slog.NewTextHandler(&access, nil)))
	h := srv.Handler()
	for _, path := range []string{"/api/fast", "/api/slow", "/api/missing"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		_, _ = io.ReadAll(rr.Result().Body)
	}

	for _, path := range []string{"/api/fast", "/api/slow", "/api/missing"} {
		if !strings.Contains(access.String(), "path="+path) {
			t.Fatalf("access log missing %s:\n%s", path, access.String())
		}
	}
	if strings.Contains(app.String(), "/api/fast") || strings.Contains(app.String(), "/api/missing") {
		t.Fatalf("application log has a fast request:\n%s", app.String())
	}
	if !strings.Contains(app.String(), "level=WARN") || !strings.Contains(app.String(), "path=/api/slow") {
		t.Fatalf("application log misses the slow request:\n%s", app.String())
	}
}

// A long poll (a request with a positive wait_s, such as the module events
// poll) may take its requested wait without being a slow request; a long poll
// that overruns its wait, and a request without one, still are.
func TestAccessLogAllowsLongPollItsWait(t *testing.T) {
	synctest.Test(t, testAccessLogAllowsLongPollItsWait)
}

func testAccessLogAllowsLongPollItsWait(t *testing.T) {
	old := slowRequest
	slowRequest = 20 * time.Millisecond
	defer func() { slowRequest = old }()

	var app bytes.Buffer
	srv := NewServer(dispatch.New(), &dispatch.Ctx{Version: "test", Log: slog.New(slog.NewTextHandler(&app, nil))})
	h := srv.accessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, _ := time.ParseDuration(r.URL.Query().Get("sleep"))
		// Advances the synctest bubble's fake clock; no real wait.
		time.Sleep(d)
	}))
	for _, target := range []string{
		"/api/poll-waited?wait_s=2&sleep=2s",
		"/api/poll-early?wait_s=25&sleep=1s",
		"/api/poll-overrun?wait_s=1&sleep=2s",
		"/api/no-wait?wait_s=0&sleep=30ms",
		"/api/bad-wait?wait_s=x&sleep=30ms",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", target, nil))
	}

	for _, path := range []string{"/api/poll-waited", "/api/poll-early"} {
		if strings.Contains(app.String(), "path="+path+" ") {
			t.Errorf("application log has the long poll %s that ended within its wait:\n%s", path, app.String())
		}
	}
	for _, path := range []string{"/api/poll-overrun", "/api/no-wait", "/api/bad-wait"} {
		if !strings.Contains(app.String(), "path="+path+" ") {
			t.Errorf("application log misses the slow request %s:\n%s", path, app.String())
		}
	}
}

type failedFlush struct{ *httptest.ResponseRecorder }

func (failedFlush) FlushError() error { return io.ErrClosedPipe }

func TestStatusWriterFlushError(t *testing.T) {
	t.Parallel()
	w := &statusWriter{ResponseWriter: failedFlush{httptest.NewRecorder()}}
	if err := http.NewResponseController(w).Flush(); err != io.ErrClosedPipe {
		t.Fatalf("flush returned %v", err)
	}
}

func TestOperationAccessLog(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const path = "/api/module/v1/operations"
		const source = "/api/module/v1/stores/workflow-source"
		for _, tc := range []struct {
			method, path string
			status       int
			warn         bool
		}{
			{"POST", source, 200, false},
			{"POST", source, 409, false},
			{"POST", source, 400, true},
			{"POST", source, 503, true},
			{"POST", source + "/id/check", 200, true},
			{"GET", source, 200, true},
			{"POST", path, 200, false},
			{"POST", path, 503, true},
			{"POST", path, 400, true},
			{"GET", path, 200, true},
			{"POST", path + "/1/log", 200, true},
			{"POST", path + "/1/finish", 200, true},
		} {
			var app, access bytes.Buffer
			srv := NewServer(dispatch.New(), &dispatch.Ctx{Log: slog.New(slog.NewTextHandler(&app, nil))})
			srv.SetAccessLog(slog.New(slog.NewTextHandler(&access, nil)))
			h := srv.accessLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(time.Second) // Advance the fake clock past slowRequest.
				w.WriteHeader(tc.status)
			}))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, nil))
			if !strings.Contains(access.String(), "path="+tc.path) || strings.Contains(app.String(), "level=WARN") != tc.warn {
				t.Errorf("%+v: access %s app %s", tc, access.String(), app.String())
			}
		}
	})
}
