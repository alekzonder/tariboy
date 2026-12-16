package agentapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestModuleRouteFallback(t *testing.T) {
	t.Parallel()
	var sawHas func(string) bool
	d := Deps{
		Capabilities: []string{"mine"},
		ModuleRoute: func(w http.ResponseWriter, r *http.Request, has func(string) bool) bool {
			sawHas = has
			if r.URL.Path != "/tools/mod/run" {
				return false
			}
			w.WriteHeader(http.StatusTeapot)
			return true
		},
	}
	h := NewServer(d).Handler()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("POST", "/tools/mod/run", nil))
	if rr.Code != http.StatusTeapot {
		t.Fatalf("module route = %d", rr.Code)
	}
	if sawHas == nil || !sawHas("mine") || sawHas("other") {
		t.Fatal("has is not the server capability check")
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/tools/nothing", nil))
	if rr.Code != http.StatusNotFound || rr.Body.String() == "" {
		t.Fatalf("unknown route = %d %s", rr.Code, rr.Body)
	}
	if ok, e := decode(t, rr.Body.Bytes()); ok || e["code"] != "not_found" {
		t.Fatalf("unknown route error = %v", e)
	}
}

func TestWriteCapabilityDisabledEqualsGated(t *testing.T) {
	t.Parallel()
	h := NewServer(Deps{}).Handler()
	want := httptest.NewRecorder()
	h.ServeHTTP(want, httptest.NewRequest("GET", "/tools/context/get", nil))
	got := httptest.NewRecorder()
	WriteCapabilityDisabled(got, "context")
	if want.Code != got.Code || want.Body.String() != got.Body.String() ||
		want.Header().Get("Content-Type") != got.Header().Get("Content-Type") {
		t.Fatalf("gated %d %q != helper %d %q", want.Code, want.Body, got.Code, got.Body)
	}
}

func TestCoreRouteTaken(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/tools/mail/{x}", true},
		{"POST", "/tools/mail/send", true},
		{"GET", "/tools/script/runs/{run}", false}, // the scripts module's
		{"POST", "/tools/loop/done", true},
		{"POST", "/tools/mod/run", false},
		{"GET", "/tools/loop/done", false},
	} {
		if got := CoreRouteTaken(c.method, c.path); got != c.want {
			t.Errorf("CoreRouteTaken(%s %s) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}
