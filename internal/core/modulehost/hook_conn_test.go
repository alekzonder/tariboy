package modulehost

import (
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// serveRawIterationModule registers the embedded module tasks with
// iteration.prepare, serves handler on its socket with a plain http.Server
// and marks it running. It returns the number of connections the server has
// open at a moment. The server ends with the test.
func serveRawIterationModule(t *testing.T, h *Host, handler http.Handler) (open func() int64) {
	t.Helper()
	env, err := h.AddEmbedded(iterationModule(modproto.HookIterationPrepare))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", env.Socket)
	if err != nil {
		t.Fatal(err)
	}
	var conns atomic.Int64
	srv := &http.Server{Handler: handler, ConnState: func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			conns.Add(1)
		case http.StateClosed, http.StateHijacked:
			conns.Add(-1)
		}
	}}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-served
	})
	if err := h.ServeEmbedded(env.Name); err != nil {
		t.Fatal(err)
	}
	return conns.Load
}

// A hook call leaves no connection open: fifty calls of iteration.prepare end
// with none open on the module's server.
func TestHookCallClosesItsConnection(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	open := serveRawIterationModule(t, h, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"focus":{"key":"","mode":"request"}}}`))
	}))
	for i := range 50 {
		if _, handled, err := h.PrepareIteration(t.Context(), modproto.IterationPrepareRequest{Agent: "bob", At: time.Now()}); !handled || err != nil {
			t.Fatalf("call %d: PrepareIteration = %v, %v", i, handled, err)
		}
	}
	if !testutil.WaitFor(2*time.Second, func() bool { return open() == 0 }) {
		t.Fatalf("%d connections stay open after 50 hook calls; want 0", open())
	}
}

// An answer larger than maxHookAnswer is an error naming the hook; the core
// does not read it whole.
func TestHookAnswerOverLimit(t *testing.T) {
	t.Parallel()
	h := moduleHost(t, nil)
	serveRawIterationModule(t, h, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"focus":{"key":"`))
		chunk := []byte(strings.Repeat("a", 1<<20))
		for range maxHookAnswer>>20 + 1 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		_, _ = w.Write([]byte(`","mode":"request"}}}`))
	}))
	_, handled, err := h.PrepareIteration(t.Context(), modproto.IterationPrepareRequest{Agent: "bob", At: time.Now()})
	if !handled || err == nil || !strings.Contains(err.Error(), "hook "+modproto.HookIterationPrepare) || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("PrepareIteration = %v, %v; want an error about the size of the answer", handled, err)
	}
}
