package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestThreadAttach(t *testing.T) {
	var b bytes.Buffer
	if err := Run(t.Context(), []string{"thread", "attach", "--help"}, nil, &b, &b); err != nil || !strings.Contains(b.String(), "/respond") {
		t.Fatal(b.String(), err)
	}
	if _, err := Builtins(nil)["thread send"].Definition.Parse([]string{"ID", "text", "--steer"}); err == nil {
		t.Fatal("steer accepted")
	}
}

func TestThreadLostReceipt(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(503) }))
	defer server.Close()
	err := remote.SendThread(t.Context(), &rpckit.HTTPClient{URL: server.URL}, map[string]string{"id": "id", "text": "private"})
	if err == nil || !strings.Contains(err.Error(), "uncertain") || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestThreadNoDaemon(t *testing.T) {
	t.Setenv("TARIBOY_BASE_DIR", t.TempDir())
	dir, err := os.MkdirTemp("/tmp", "tc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("TARIBOY_RUNTIME_DIR", dir)
	t.Setenv("TARIBOY_RPC_URL", "")
	err = Run(t.Context(), []string{"thread", "send", "ID", "private text"}, nil, io.Discard, io.Discard)
	if ExitCode(err) != 3 || strings.Contains(err.Error(), "private text") {
		t.Fatal(err)
	}
}

func TestThreadRecoveryDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var reg rpckit.Registry
	var watches atomic.Int32
	err := rpckit.Register(&reg, "core.thread.watch", func(ctx context.Context, c core.ThreadCursor) (bool, error) {
		peer := rpckit.PeerFromContext(ctx)
		switch watches.Add(1) {
		case 1:
			for _, b := range []core.ThreadBatch{{RunID: "run", Seq: 7}, {RunID: "run", Seq: 15, Gap: true}} {
				if err := peer.Notify(ctx, "core.thread.events", b); err != nil {
					return false, err
				}
			}
			return true, nil
		case 2:
			peer.Close() // Drop the acknowledgment.
			return true, nil
		case 3:
			return true, nil
		case 4:
			if c.RunID != "run" || c.After != 7 {
				t.Errorf("advanced past lost recovery: %+v", c)
			}
		}
		return false, &rpckit.Error{Code: -32003, Message: "access denied"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "core.thread.get", func(ctx context.Context, _ struct{ ID string }) (map[string]string, error) {
		if watches.Load() == 3 {
			rpckit.PeerFromContext(ctx).Close()
		}
		return map[string]string{"run_id": "run"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := rpckit.Register(&reg, "core.thread.history", func(ctx context.Context, _ map[string]string) ([]string, error) {
		if p := rpckit.PeerFromContext(ctx); p != nil {
			p.Close()
		}
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(&reg)
	defer server.Close()
	token := t.TempDir() + "/token"
	if err := os.WriteFile(token, []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TARIBOY_RPC_URL", server.URL+"/rpc")
	err = threadStream(ctx, config.Config{TokenFile: token}, "id", nil, io.Discard, true)
	if e, ok := errors.AsType[*rpckit.Error](err); !ok || e.Code != -32003 || watches.Load() != 4 {
		t.Fatal(err, watches.Load())
	}
}
