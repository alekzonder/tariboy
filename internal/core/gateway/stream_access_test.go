package gateway

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/coder/websocket"
)

// syncBuffer is a bytes.Buffer safe for a logger and a reader at once.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The API server's access log records a stream route proxied to its module
// with the status the client got, 101 Switching Protocols, as it does for the
// core's own WebSocket routes.
func TestStreamRouteAccessLogRecordsTheUpgrade(t *testing.T) {
	t.Parallel()
	sock, _ := unixModule(t, &echoModule{})
	reg := registry.New()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := api.NewServer(reg, &registry.Ctx{Version: "test", Log: log})
	access := &syncBuffer{}
	srv.SetAccessLog(slog.New(slog.NewJSONHandler(access, nil)))
	gw := New(reg, NewSocketBackend(func(string) (string, bool) { return sock, true }),
		func() string { return testPrincipal }, log, srv.RouteTaken)
	srv.SetGateway(gw)
	must(t, gw.Activate(streamManifest()))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL(ts, "/api/demo/ws"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ws.Read(ctx); err != nil {
		t.Fatal(err)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")
	// The line is written once the proxied stream has ended.
	if !testutil.WaitFor(10*time.Second, func() bool { return strings.Contains(access.String(), `"path":"/api/demo/ws"`) }) {
		t.Fatalf("no access log line for the stream: %q", access.String())
	}
	if line := access.String(); !strings.Contains(line, `"status":101`) {
		t.Fatalf("access log = %q, want status 101", line)
	}
}
