package aiproxy

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTranscriptLifecycle(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	o := Owner{Thread: "demo"}
	const body = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":3}}}\n\n"
	entered, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if strings.Contains(string(data), "late") {
			close(entered)
			<-release
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, body)
	}))
	defer upstream.Close()
	cfg := Config{TranscriptBodies: true, OpenAIURL: upstream.URL, OpenAIKey: "private-key", InputPerMillion: 1, AgentBudget: 1e-6}
	p := start(t, dir, cfg)
	prepareRun := func(run string) string {
		env, err := p.PrepareOwner(ctx, o, run)
		if err != nil {
			t.Fatal(err)
		}
		return env["OPENAI_BASE_URL"] + "/responses"
	}
	send := func(endpoint, instructions string) error {
		resp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"instructions":"`+instructions+`","input":"question"}`))
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if string(got) != body {
			return fmt.Errorf("wrong response, HTTP %d", resp.StatusCode)
		}
		return err
	}
	old := prepareRun("first")
	if err := send(old, "one"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- send(old, "late") }()
	<-entered
	p.FinishOwner(o, "first")
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	next := prepareRun("second")
	p.FinishOwner(o, "first")
	post(t, old, 403)
	if err := send(next, "two"); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.ActiveThread = func(id, run string) (bool, error) { return id == "demo" && run == "second", nil }
	p = start(t, dir, cfg)
	if prepareRun("second") != next {
		t.Fatal("lost active thread")
	}
	p.FinishOwner(o, "second")
	f, err := os.Open(filepath.Join(dir, "threads", "demo", "proxy-transcript.jsonl.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(gz)
	if err != nil || strings.Count(string(data), "\n") != 3 {
		t.Fatal("bad archive", err)
	}
	if _, err := p.db.Exec("DELETE FROM ai_requests"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := p.Reindex(ctx); err != nil {
			t.Fatal(err)
		}
	}
	page, err := p.Transcript(ctx, o, 0, true)
	if err != nil || page.Warning != "" || len(page.Calls) != 3 || string(page.Calls[1].Response) != body || string(page.Calls[1].Request) != `{"instructions":"late","input":"question"}` {
		t.Fatal("missing raw calls", err, page.Warning)
	}
	view, err := p.Transcript(ctx, o, page.Calls[0].ID, false)
	if err != nil || len(view.Calls) != 2 || view.Calls[0].Instructions != "late" || view.Calls[0].Answer != "hello" || view.Calls[0].Response != nil || len(view.Calls[0].Messages) != 0 {
		t.Fatal("bad timeline", err)
	}
	u, err := p.UsageOwner(ctx, o)
	if err != nil || u.Requests != 3 || u.InputTokens != 9 || u.CostUSD != 9e-6 {
		t.Fatal(u, err)
	}
}

func TestTranscriptPrivacy(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "500")
		fmt.Fprint(w, `{"text":"sensitive"`)
	}))
	defer upstream.Close()
	dir := filepath.Join(t.TempDir(), "proxy")
	p := start(t, dir, Config{OpenAIKey: "sensitive", OpenAIURL: upstream.URL})
	o := Owner{Agent: "a", Iteration: "1"}
	endpoint := prepare(t, p, "a", "1")["OPENAI_BASE_URL"] + "/responses"
	resp, err := http.Post(endpoint, "application/json", strings.NewReader(`{"input":"sensitive"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	path := filepath.Join(dir, "agents", "a", "iterations", "1", "proxy-transcript.jsonl")
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "sensitive") {
		t.Fatal("unsafe storage", err)
	}
	page, err := p.Transcript(t.Context(), o, 0, true)
	if err != nil || len(page.Calls) != 1 || !page.Calls[0].Partial || page.Calls[0].Status == "ok" {
		t.Fatal("missing partial", err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Transcript(t.Context(), o, 0, true); err == nil {
		t.Fatal("followed symlink")
	}
}

func TestTimeline(t *testing.T) {
	var h timeline
	c := Call{Bodies: true, Request: []byte(`{"system":[{"type":"text","text":"rules"}],"messages":[{"role":"user","content":"question"}]}`), Response: []byte(`{"content":[{"type":"text","text":"answer"},{"type":"tool_use","id":"id","name":"read","input":{"path":"file"}}]}`)}
	h.normalize(&c)
	if c.Instructions != "rules" || c.Answer != "answer" || len(c.Tools) != 1 || c.Tools[0].ID != "id" {
		t.Fatal(c)
	}
	c = Call{Bodies: true, Request: []byte(`{"system":"rules","messages":[{"role":"user","content":"question"},{"role":"user","content":[{"type":"tool_result","tool_use_id":"id","content":"result"}]}]}`), Stream: true, Response: []byte("data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"next\"}}\n\n")}
	h.normalize(&c)
	if c.InstructionsChanged || len(c.Messages) != 1 || c.Messages[0].ID != "id" || c.Answer != "next" {
		t.Fatal(c)
	}
	c = Call{Bodies: true, Request: []byte(`{"input":"new context"}`), Response: []byte(`{"output":[{"type":"function_call","id":"fc","call_id":"call","name":"read","arguments":"{}"}]}`)}
	h.normalize(&c)
	if !c.Replaced || !c.InstructionsChanged || len(c.Tools) != 1 || c.Tools[0].ID != "call" {
		t.Fatal(c)
	}
}

func TestTranscriptRecovery(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	o := Owner{Agent: "a", Iteration: "1"}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"error":{"message":"provider-secret"},"usage":{"input_tokens":3}}`)
	}))
	defer upstream.Close()
	p := start(t, dir, Config{OpenAIKey: "provider-secret", OpenAIURL: upstream.URL, TranscriptBodies: true, AgentBudget: 1e-6, InputPerMillion: 1})
	endpoint := prepare(t, p, "a", "1")["OPENAI_BASE_URL"] + "/responses"
	post(t, endpoint, 502)
	path := filepath.Join(dir, "agents", "a", "iterations", "1", "proxy-transcript.jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"owner":`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	post(t, endpoint, 429)
	page, err := p.Transcript(ctx, o, 0, true)
	if err != nil || len(page.Calls) != 2 || page.Warning == "" || page.Calls[0].Bodies || page.Calls[0].Response != nil || page.Calls[1].Status != "budget_block" || page.Calls[1].Model != "example" {
		t.Fatal("missing damage warning, redaction or budget refusal", err)
	}
	if err := p.Reindex(ctx); err == nil {
		t.Fatal("corrupt transcript not reported")
	}
}
