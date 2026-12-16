package scripts

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// TestStalledAgentUploadDoesNotHoldTheState: an agent route reads its body
// before it takes the state, so a client that stalls mid-upload cannot keep
// module.stop (which clears the state) waiting.
func TestStalledAgentUploadDoesNotHoldTheState(t *testing.T) {
	t.Parallel()
	core := newFakeCore()
	core.addAgent("smoke", t.TempDir(), t.TempDir())
	m := New(Config{Version: "0.116.0"})
	m.serve(&state{core: core, ctl: newFakeControl()})
	h := m.Handler()

	body, upload := io.Pipe()
	r := httptest.NewRequest("POST", "/tools/script/run", body)
	r.Header.Set(modproto.HeaderCaller, "agent")
	r.Header.Set(modproto.HeaderAgent, "smoke")
	w := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		h.ServeHTTP(w, r)
		close(served)
	}()
	if _, err := upload.Write([]byte(`{"name":"ci",`)); err != nil {
		t.Fatal(err)
	}

	cleared := make(chan struct{})
	go func() {
		m.serve(nil)
		close(cleared)
	}()
	select {
	case <-cleared:
	case <-time.After(5 * time.Second):
		t.Fatal("clearing the state waited for a stalled upload")
	}
	_ = upload.Close()
	<-served
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("after the stop the call answered %d %s, want 503", w.Code, w.Body)
	}
}
