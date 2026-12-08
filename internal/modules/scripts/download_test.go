package scripts

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// harnessModule serves the module on the harness store and a supervisor.
func harnessModule(t *testing.T, hs *harness) (*Module, *Supervisor) {
	t.Helper()
	sup := hs.start(t)
	m := New(Config{Version: "0.116.0", Log: discardLog()})
	m.serve(&state{core: hs.core, ctl: sup, st: hs.st, sup: sup})
	return m, sup
}

// TestDownloadStreamsTheRunLog: the whole log as an attachment with the
// headers of the daemon's serveScriptLogDownload.
func TestDownloadStreamsTheRunLog(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m, sup := harnessModule(t, hs)
	_, run, err := sup.RunOnce("worker", CreateOnce{Name: "hello", Description: "d", Command: "echo hello-download"})
	if err != nil {
		t.Fatal(err)
	}
	run = hs.awaitRun(t, run.ID, func(r Run) bool { return r.Status == RunSucceeded })
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/agents/worker/script-runs/"+run.ID+"/download", nil))
	if w.Code != 200 {
		t.Fatalf("download = %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("content type = %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="`+run.ID+`.log"` {
		t.Fatalf("content disposition = %q", cd)
	}
	if !strings.Contains(w.Body.String(), "hello-download") || !strings.HasPrefix(w.Body.String(), "cwd: ") {
		t.Fatalf("body = %q", w.Body.String())
	}
}

func TestDownloadErrors(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	m, _ := harnessModule(t, hs)
	for _, tc := range []struct {
		path, code string
		status     int
	}{
		{"/api/agents/Bad.Name/script-runs/srun-1/download", "bad_request", 400},
		{"/api/agents/worker/script-runs/srun-missing/download", "not_found", 404},
		{"/api/agents/other/script-runs/srun-missing/download", "not_found", 404},
	} {
		w := httptest.NewRecorder()
		m.Handler().ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) || w.Header().Get("Content-Disposition") != "" {
			t.Errorf("%s = %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	if w := httptest.NewRecorder(); true {
		New(Config{}).Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/agents/worker/script-runs/srun-1/download", nil))
		if w.Code != 503 {
			t.Fatalf("download before start = %d", w.Code)
		}
	}
}

func TestSafeAttachmentPart(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"srun-a-1.log": "srun-a-1.log", "a b/c\"d": "a_b_c_d", "": "audit"} {
		if got := safeAttachmentPart(in); got != want {
			t.Errorf("safeAttachmentPart(%q) = %q, want %q", in, got, want)
		}
	}
}
