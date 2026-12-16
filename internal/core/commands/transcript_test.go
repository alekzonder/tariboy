package commands

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestTranscriptHandler(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	agent := "a1"
	iter := "a1-20260710-1"
	dir := agentdir.New(filepath.Join(base, "agents"), agent).IterationDir(iter)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"meta":{"TS":"2026-07-10T00:00:00Z","Provider":"anthropic","Model":"m","InputTokens":3},"request":"eyJzeXN0ZW0iOiJTMSIsIm1lc3NhZ2VzIjpbeyJyb2xlIjoidXNlciIsImNvbnRlbnQiOiJoaSJ9XX0=","response":"eyJzdG9wX3JlYXNvbiI6ImVuZF90dXJuIiwiY29udGVudCI6W3sidHlwZSI6InRleHQiLCJ0ZXh0Ijoib2sifV19"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "proxy-transcript.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := transcriptCommand()
	ctx := &dispatch.Ctx{BaseDir: base}

	out, err := registry.Call(ctx, context.Background(), cmd, registry.Params{"name": agent, "id": iter})
	if err != nil {
		t.Fatal(err)
	}
	m := out.(TranscriptResult)
	if m.Count != 1 {
		t.Fatalf("want 1 call, got %v", m.Count)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"instructions":"S1"`) {
		t.Fatalf("marshaled output missing instructions: %s", b)
	}
	if !strings.Contains(string(b), `"text":"ok"`) {
		t.Fatalf("marshaled output missing response text: %s", b)
	}

	rawOut, err := registry.Call(ctx, context.Background(), cmd, registry.Params{"name": agent, "id": iter, "raw": "true"})
	if err != nil {
		t.Fatal(err)
	}
	rm := rawOut.(TranscriptResult)
	if rm.Count != 1 {
		t.Fatalf("want 1 raw call, got %v", rm.Count)
	}
	rb, err := json.Marshal(rm)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rb), `{\"system\":\"S1\"`) {
		t.Fatalf("raw output missing decoded request: %s", rb)
	}
	if !strings.Contains(string(rb), `{\"stop_reason\":\"end_turn\"`) {
		t.Fatalf("raw output missing decoded response: %s", rb)
	}
}
