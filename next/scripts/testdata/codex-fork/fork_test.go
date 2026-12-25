package codexfork

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

// Exercise the installed App Server against a private Responses provider.
func TestNativeFork(t *testing.T) {
	var mu sync.Mutex
	var inputs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var body struct{ Input json.RawMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		inputs = append(inputs, string(body.Input))
		n := len(inputs)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `event: response.created
data: {"type":"response.created","response":{"id":"resp_%[1]d","model":"gpt-5.4","status":"in_progress","created_at":1}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"msg_%[1]d","role":"assistant","type":"message","status":"completed","content":[{"type":"output_text","text":"OK","annotations":[]}]}}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_%[1]d","model":"gpt-5.4","status":"completed","output":[],"created_at":1}}

`, n)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	home := t.TempDir()
	cfg := harnesskit.Config{
		Harness: "codex", Model: "gpt-5.4", PermissionMode: "auto-review", CWD: home,
		Env: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TARIBOY_BASE_DIR=" + home + "/base", "TARIBOY_RUNTIME_DIR=" + home + "/run",
			"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost"},
	}
	caps, err := cfg.PermissionCatalog(ctx)
	if err != nil || caps.Fork != harnesskit.Supported {
		t.Fatalf("install a supported Codex release: %v, %v", caps.Fork, err)
	}
	t.Log("Codex", caps.Version)
	if caps.Version == "0.180.0" {
		cfg.PermissionMode = "default"
	}
	nativeURL := server.URL
	if caps.Version == caps.VerifiedVersion {
		cfg.Proxy = &harnesskit.Proxy{BaseURL: server.URL + "/v1"}
		nativeURL += "/unmanaged" // The fixture rejects a proxy bypass.
	}
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := `model_provider="fixture"
check_for_update_on_startup=false
[model_providers.fixture]
name="fixture"
wire_api="responses"
base_url="` + nativeURL + `/v1"
`
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	run := func(resume, fork, prompt string) string {
		t.Helper()
		c := cfg
		c.SessionID, c.ForkSessionID = resume, fork
		s, err := harnesskit.Open(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if s.Capabilities().Resume != harnesskit.Supported {
			t.Fatal("resume unavailable")
		}
		if s.ID() == "" || s.ID() == fork || resume != "" && s.ID() != resume {
			t.Fatal("unexpected session binding")
		}
		if prompt == "" {
			return s.ID()
		}
		if err := s.Send(prompt); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case e, ok := <-s.Events():
				if !ok || e.Kind == "error" {
					t.Fatalf("turn failed: %s", e.Status)
				}
				if e.Kind == "done" {
					if e.Status != "completed" {
						t.Fatal(e.Status)
					}
					return s.ID()
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}

	source := run("", "", "source_marker")
	child := run("", source, "")
	run(child, "", "child_marker")
	run(source, "", "parent_marker")
	mu.Lock()
	defer mu.Unlock()
	if len(inputs) != 3 {
		t.Fatalf("expected only the three explicit prompts, got %d requests", len(inputs))
	}
	for i, marker := range []string{"source_marker", "child_marker", "parent_marker"} {
		if !strings.Contains(inputs[i], "source_marker") || !strings.Contains(inputs[i], marker) {
			t.Errorf("request %d lost the source or its prompt", i+1)
		}
	}
	if strings.Contains(inputs[2], "child_marker") {
		t.Error("child input appeared in the source session")
	}
}
