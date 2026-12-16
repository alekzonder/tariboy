package cli

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/commands"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestParseCp(t *testing.T) {
	t.Parallel()
	name, remote, local, up, err := parseCp("./a.txt", "")
	if err != nil || name != "" || remote != "" || local != "./a.txt" || !up {
		t.Fatalf("upload parse: %q %q %q %v %v", name, remote, local, up, err)
	}
	name, remote, local, up, err = parseCp("smoke:out.txt", "./b.txt")
	if err != nil || name != "smoke" || remote != "out.txt" || local != "./b.txt" || up {
		t.Fatalf("download parse: %q %q %q %v %v", name, remote, local, up, err)
	}
	if _, _, _, _, err := parseCp("a.txt", "smoke:in.txt"); err == nil {
		t.Fatal("agent-scoped upload accepted")
	}
	if _, _, _, _, err := parseCp("smoke:out.txt", ""); err == nil {
		t.Fatal("download without destination accepted")
	}
	if _, _, _, _, err := parseCp("a.txt", "b.txt"); err == nil {
		t.Fatal("cp with no agent side should error")
	}
}

func TestCpSharedUpload(t *testing.T) {
	t.Parallel()
	c := &dispatch.Ctx{BaseDir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	socket := filepath.Join(t.TempDir(), "api.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(api.NewServer(commands.BuildRegistry(), c).Handler())
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()
	src := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(src, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, _ := testRegistry().Get("cp")
	result, err := registry.Call(&Ctx{Socket: socket}, context.Background(), cmd, registry.Params{"src": src})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct{ Abs string }
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(saved.Abs)
	if err != nil || string(contents) != "shared" || !strings.HasPrefix(saved.Abs, filepath.Join(c.BaseDir, "files")+string(os.PathSeparator)) {
		t.Fatalf("upload result %s, contents %q: %v", data, contents, err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/api/agents/unused/files", strings.NewReader("{}"))
	server.Config.Handler.ServeHTTP(response, request)
	if response.Code != http.StatusMethodNotAllowed && response.Code != http.StatusNotFound {
		t.Fatalf("old upload route remains: %d", response.Code)
	}
}

func TestCpSharedUploadUsesRawBody(t *testing.T) {
	t.Parallel()
	type seenRequest struct {
		path, name, contentType, body string
		contentLength                 int64
	}
	seen := make(chan seenRequest, 1)
	socket := filepath.Join(t.TempDir(), "api.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen <- seenRequest{r.URL.Path, r.URL.Query().Get("name"), r.Header.Get("Content-Type"), string(body), r.ContentLength}
		api.WriteOK(w, map[string]any{"path": "files/id/notes.txt", "abs": "/server/files/id/notes.txt", "bytes": len(body)})
	}))
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	defer server.Close()

	src := filepath.Join(t.TempDir(), "notes #1.txt")
	if err := os.WriteFile(src, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd, _ := testRegistry().Get("cp")
	if _, err := registry.Call(&Ctx{Socket: socket}, context.Background(), cmd, registry.Params{"src": src}); err != nil {
		t.Fatal(err)
	}
	got := <-seen
	if got.path != "/api/files/raw" || got.name != "notes #1.txt" || got.contentType != "application/octet-stream" || got.body != "shared" || got.contentLength != 6 {
		t.Fatalf("request = %+v", got)
	}
}
