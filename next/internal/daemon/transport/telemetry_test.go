package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
)

func TestTelemetryBoundary(t *testing.T) {
	s := Server{ctx: context.Background(), slots: make(chan struct{}, 1), access: Access{Kind: Legacy, Settings: &Settings{}}}
	request := func(method string, want int) {
		t.Helper()
		q := httptest.NewRequest(method, "http://127.0.0.1/telemetry", strings.NewReader("[]"))
		q.RemoteAddr = "127.0.0.1:1234"
		q.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, q)
		if w.Code != want {
			t.Fatalf("%s got %d expected %d", method, w.Code, want)
		}
	}
	request("POST", 401)
	s.access.Kind = Local
	request("POST", 404)
	request("GET", 200)
	s.access.Recovery = true
	request("GET", 403)
	s.access.Recovery = false
	p, err := telemetry.Open(t.TempDir()+"/telemetry", telemetry.Options{Tracing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	s.access.Settings.Telemetry = p
	s.access.Settings.Identity.Instance = "daemon_test"
	s.access.Settings.incoming.until = time.Now().Add(time.Minute)
	s.access.Settings.incoming.counts = map[string]int{"local": 9999}
	request("POST", 429)
	s.access.Kind = Admin
	q := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/telemetry", nil)
	w := httptest.NewRecorder()
	s.serveAuthorized(w, q, "local")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}
