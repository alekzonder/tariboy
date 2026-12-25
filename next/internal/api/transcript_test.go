package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestTranscriptAccess(t *testing.T) {
	ctx := t.Context()
	a, err := New(nil, Identity{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"core.transcript", "daemon.reindex"} {
		if err := a.Registry.Call(ctx, method, map[string]any{}, nil); err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Errorf("%s: %v", method, err)
		}
	}
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "program"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"core.agent.list", "core.transcript", "daemon.reindex"} {
		manifest := fmt.Sprintf(`{"name":"sample","version":"1","protocol":1,"binary":"program","permissions":{"methods":[%q]}}`, method)
		if err := os.WriteFile(filepath.Join(dir, "module.json"), []byte(manifest), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Modules.Preview(ctx, dir); (err == nil) != (method == "core.agent.list") {
			t.Fatal(method, err)
		}
	}
}

func TestTranscriptOwnerAndSize(t *testing.T) {
	ctx := t.Context()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"output":[]}`)
	}))
	defer upstream.Close()
	proxy, err := aiproxy.Open(filepath.Join(t.TempDir(), "proxy"), aiproxy.Config{OpenAIKey: "fake", OpenAIURL: upstream.URL, TranscriptBodies: true})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	a, err := New(nil, Identity{}, proxy)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []map[string]any{{}, {"agent": "alice"}, {"agent": "alice", "iteration": "it", "thread": "x"}, {"thread": "../x"}, {"thread": "x", "after": -1}} {
		var e *rpckit.Error
		if err := a.Registry.Call(ctx, "core.transcript", p, nil); !errors.As(err, &e) || e.Code != -32602 {
			t.Error(p, err)
		}
	}
	for _, method := range []string{"daemon.usage", "core.transcript"} {
		if err := a.Registry.Call(ctx, method, map[string]string{"thread": "empty"}, nil); err != nil {
			t.Error(method, err)
		}
	}
	env, err := proxy.Prepare(ctx, "alice", "it", "stub")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"input":"private-body` + strings.Repeat("x", rpckit.MaxMessageSize) + `"}`
	res, err := http.Post(env["OPENAI_BASE_URL"]+"/responses", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	var missing aiproxy.Page
	if err := a.Registry.Call(ctx, "core.transcript", map[string]any{"agent": "bob", "iteration": "it", "raw": true}, &missing); err != nil || len(missing.Calls) != 0 {
		t.Fatal("unrelated agent", err)
	}
	err = a.Registry.Call(ctx, "core.transcript", map[string]any{"agent": "alice", "iteration": "it", "raw": true}, nil)
	if err == nil || !strings.Contains(err.Error(), "RPC") || strings.Contains(err.Error(), "private-body") {
		t.Fatal("missing safe size diagnostic", err)
	}
}

func TestTranscriptPageFitsRPC(t *testing.T) {
	body := make([]byte, rpckit.MaxMessageSize/2)
	page, err := fitTranscript(aiproxy.Page{Calls: []aiproxy.Call{{ID: 1, Request: body}, {ID: 2, Request: body}}, Next: 2})
	if err != nil || !page.More || page.Next != 1 || len(page.Calls) != 1 {
		t.Fatal("expected a complete first call and continuation cursor", err)
	}
}

func TestAgentThreadAccounting(t *testing.T) {
	ctx := t.Context()
	r, err := core.Open(core.Options{BaseDir: t.TempDir(), RuntimeDir: t.TempDir(), ShimBin: "true", MailBin: "true", Environment: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Tariboyfile.yaml"), []byte("schema_version: 4\nprompts:\n  - file: ./hello.md\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hello.md"), []byte("Hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Images.Build(dir, "demo", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Agents.Create(ctx, core.AgentConfig{Name: "bob", Image: "demo", Harness: "stub", PermissionMode: "default", SessionPolicy: "persistent"}); err != nil {
		t.Fatal(err)
	}
	// An empty PATH fails launch after reserving the iteration and thread.
	first, _ := r.Iterations.Start(ctx, "bob")
	second, _ := r.Iterations.Start(ctx, "bob")
	if first.ThreadID == "" || first.ThreadID != second.ThreadID || first.ID == second.ID {
		t.Fatal(first, second)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"output":[],"usage":{"input_tokens":3}}`)
	}))
	defer upstream.Close()
	proxy, err := aiproxy.Open(filepath.Join(t.TempDir(), "proxy"), aiproxy.Config{OpenAIKey: "fake", OpenAIURL: upstream.URL, InputPerMillion: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	a, err := New(r, Identity{}, proxy)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, "unrelated", second.ID} {
		env, err := proxy.Prepare(ctx, "bob", id, "stub")
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.Post(env["OPENAI_BASE_URL"]+"/responses", "application/json", strings.NewReader(`{"input":"hi"}`))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(res.Status)
		}
		proxy.Finished("bob", id)
	}
	var usage aiproxy.Usage
	if err := a.Registry.Call(ctx, "daemon.usage", aiproxy.Owner{Thread: first.ThreadID}, &usage); err != nil || usage.Requests != 2 || usage.InputTokens != 6 || usage.CostUSD != 6e-6 {
		t.Fatal(usage, err)
	}
	var page aiproxy.Page
	filter := transcriptParams{Thread: first.ThreadID}
	if err := a.Registry.Call(ctx, "core.transcript", filter, &page); err != nil || len(page.Calls) != 2 || page.Calls[0].Owner.Iteration != first.ID || page.Calls[1].Owner.Iteration != second.ID || page.Warning != "" {
		t.Fatal(page, err)
	}
	filter.After = page.Calls[0].ID
	if err := a.Registry.Call(ctx, "core.transcript", filter, &page); err != nil || len(page.Calls) != 1 || page.Calls[0].Owner.Iteration != second.ID || page.Next <= filter.After {
		t.Fatal(page, err)
	}
	if total, err := proxy.Usage(ctx, "bob", ""); err != nil || total.Requests != 3 {
		t.Fatal(total, err)
	}
}
