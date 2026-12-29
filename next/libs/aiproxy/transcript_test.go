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
	"time"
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
	for _, table := range []string{"ai_requests", "audit_heads"} {
		if _, err := p.db.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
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

func TestEscapedCredentials(t *testing.T) {
	p := start(t, filepath.Join(t.TempDir(), "state"), Config{OpenAIKey: "api-key"})
	o := Owner{Thread: "t"}
	for _, c := range []Call{
		{Request: []byte(`{"input":"lease\u002dtoken"}`)},
		{Response: []byte(`{"ignored":"api\u002dkey"}`)},
		{Stream: true, Response: []byte("data: {\"ignored\":\"api\\u002dkey\"}\n\n")},
		{Stream: true, Response: []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"api-\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"key\"}\n\n")},
	} {
		c.Owner, c.Status, c.Bodies = o, "ok", true
		p.finalize(t.Context(), "lease-token", &c)
		if c.Bodies || c.Request != nil || c.Response != nil {
			t.Error("credential stored")
		}
	}
}

func TestTranscriptMissingIndex(t *testing.T) {
	ctx := t.Context()
	p := start(t, filepath.Join(t.TempDir(), "state"), Config{})
	endpoint := prepare(t, p, "a", "1")["OPENAI_BASE_URL"] + "/responses"
	post(t, endpoint, 404)
	if _, err := p.db.Exec("DELETE FROM ai_requests"); err != nil {
		t.Fatal(err)
	}
	post(t, endpoint, 404)
	if err := p.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := p.Transcript(ctx, Owner{Agent: "a", Iteration: "1"}, 0, true)
	if err != nil || len(page.Calls) != 2 || page.Calls[1].ID != 2 {
		t.Fatal("lost request", err)
	}
}

func TestTranscriptFailureIsolation(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "state")
	p := start(t, dir, Config{})
	o := Owner{Thread: "bad"}
	env, err := p.PrepareOwner(ctx, o, "run")
	if err != nil {
		t.Fatal(err)
	}
	post(t, env["OPENAI_BASE_URL"]+"/responses", 404)
	path := filepath.Join(dir, "threads", "bad", archive)
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	p.FinishOwner(o, "run")
	good := Owner{Agent: "a", Iteration: "1"}
	post(t, prepare(t, p, "a", "1")["OPENAI_BASE_URL"]+"/responses", 404)
	page, err := p.Transcript(ctx, good, 0, false)
	if err != nil || page.Warning != "" {
		t.Error("unrelated warning", err)
	}
	if _, err := p.db.Exec("DELETE FROM ai_requests"); err != nil {
		t.Fatal(err)
	}
	if err := p.Reindex(ctx); err == nil {
		t.Fatal("unsafe archive accepted")
	}
	page, err = p.Transcript(ctx, good, 0, false)
	if err != nil || page.Warning != "" {
		t.Error("healthy owner skipped", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := p.Reindex(ctx); err != nil {
		t.Fatal("repair failed", err)
	}
	page, err = p.Transcript(ctx, o, 0, false)
	if err != nil || page.Warning != "" {
		t.Fatal("stale warning", err)
	}
}

func TestInterleavedTools(t *testing.T) {
	for _, events := range []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"A","arguments":"{"}},{"index":1,"id":"b","function":{"name":"B","arguments":"["}}]}},{"index":1,"delta":{"tool_calls":[{"index":0,"id":"c","function":{"name":"C","arguments":"1"}}]}}]}

data: {"choices":[{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"0"}}]}},{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"]"}},{"index":0,"function":{"arguments":"}"}}]}}]}

`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"a","name":"A","input":{}}}

data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"b","name":"B","input":{}}}

data: {"type":"content_block_delta","index":1,"delta":{"partial_json":"{"}}

data: {"type":"content_block_delta","index":2,"delta":{"partial_json":"[]"}}

data: {"type":"content_block_delta","index":1,"delta":{"partial_json":"}"}}

`,
	} {
		c := Call{Bodies: true, Stream: true, Request: []byte("{}"), Response: []byte(events)}
		var h timeline
		h.normalize(&c)
		n := 2
		if strings.Contains(events, "choices") {
			n = 3
		}
		if len(c.Tools) != n || c.Tools[0].Text != "{}" || c.Tools[1].Text != "[]" || n == 3 && c.Tools[2].Text != "10" {
			t.Error(c.Tools)
		}
	}
}

func TestDelayedStreamEOF(t *testing.T) {
	for _, event := range []string{"response.completed", "message_stop", "response.output_text.delta"} {
		t.Run(event, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"type\":%q}\n\n", event)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer upstream.Close()
			done := make(chan Progress, 1)
			cfg := Config{OpenAIURL: upstream.URL, OpenAIKey: "api-key"}
			cfg.Observe = func(string, string, bool) func(Progress) {
				return func(e Progress) {
					if !e.First {
						done <- e
					}
				}
			}
			p := start(t, filepath.Join(t.TempDir(), "state"), cfg)
			resp, err := http.Post(prepare(t, p, "a", "1")["OPENAI_BASE_URL"]+"/responses", "application/json", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			var final Progress
			select {
			case final = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("missing progress after client disconnect")
			}
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
				page, err := p.Transcript(t.Context(), Owner{Agent: "a", Iteration: "1"}, 0, false)
				if err != nil {
					t.Fatal(err)
				}
				if len(page.Calls) == 0 {
					continue
				}
				c := page.Calls[0]
				if final.Status != c.Status || final.Bytes <= 0 || final.HTTPStatus != 200 {
					t.Fatal("unexpected final progress", final)
				}
				if complete := event != "response.output_text.delta"; complete != (c.Status == "ok") || complete == c.Partial {
					t.Fatal(c.Status, c.Partial)
				}
				return
			}
			t.Fatal("missing call")
		})
	}
}
