package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/cli/remote"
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
