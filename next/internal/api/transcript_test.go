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
		if err := a.Registry.Call(ctx, method, map[string]any{}, nil); err == nil || !strings.Contains(err.Error(), "disabled") {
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
