package harnesskit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestClaudeHistoryMCPArguments(t *testing.T) {
	dir := t.TempDir()
	data := `{"sessionId":"s","type":"assistant","message":{"content":[{"type":"tool_use","name":"mcp__test__get","input":{"id":9007199254740993}}]}}`
	if err := os.WriteFile(filepath.Join(dir, "s.jsonl"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	events, _, err := claudeHistory(t.Context(), dir, "s")
	if err != nil || len(events) != 1 || events[0].Call != `mcp__test__get({"id":9007199254740993})` {
		t.Fatal(events, err)
	}
}

func TestClaudeStreamJSON(t *testing.T) {
	c := fake(t, "claude")
	c.Model, c.Effort, c.PermissionMode = "alias", "low", "accept-edits"
	c.Env = append(c.Env, "ANTHROPIC_AUTH_TOKEN=private", "TEST_SETTINGS=1")
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if caps := s.Capabilities(); caps.Version != "2.1.346" || caps.Proxy != Supported || caps.Steering != Unsupported || caps.PermissionMode != "accept-edits" || caps.Effort != "low" {
		t.Fatal(caps)
	}
	send := func(text string) {
		t.Helper()
		if err := s.Send(text); err != nil {
			t.Fatal(err)
		}
	}
	if !claudeID.MatchString(s.ID()) {
		t.Fatal(s.ID())
	}
	send("stream")
	if got := nextEvent(t, s, "delta").Text + nextEvent(t, s, "delta").Text; got != "世界🌎" {
		t.Fatal(got)
	}
	nextEvent(t, s, "done")
	send("message")
	if e := nextEvent(t, s, "delta"); e.Text != "message" {
		t.Fatal(e)
	}
	nextEvent(t, s, "done")
	send("final")
	if e := nextEvent(t, s, "delta"); e.Text != "final" {
		t.Fatal(e)
	}
	nextEvent(t, s, "done")
	send("ask")
	p := nextEvent(t, s, "permission")
	if p.Text != "execute" || s.Respond(p.PermissionID, "deny") != nil || s.Respond(p.PermissionID, "allow") != ErrInvalid {
		t.Fatal(p)
	}
	nextEvent(t, s, "done")
	send("ask")
	p = nextEvent(t, s, "permission")
	if s.Send("busy") != ErrBusy || s.Cancel() != nil || s.Respond(p.PermissionID, "allow") != ErrInvalid {
		t.Fatal(p)
	}
	if e := nextEvent(t, s, "done"); e.Status != "cancelled" {
		t.Fatal(e)
	}
	send("large")
	if err = s.Respond(nextEvent(t, s, "permission").PermissionID, "allow"); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, s, "done")
	send("reject")
	if e := nextEvent(t, s, "error"); e.Status != "rejected" || e.Text != "" {
		t.Fatal(e)
	}
	for _, kind := range []string{"thinking_delta", "input_json_delta"} {
		send(kind)
		if e := nextEvent(t, s, "error"); e.Status != "failed" || e.Text != "" {
			t.Errorf("%s: %+v", kind, e)
		}
	}
	send("lost")
	if e := nextEvent(t, s, "error"); e.Status != "disconnected" {
		t.Fatal(e)
	}
}

func TestClaudeResume(t *testing.T) {
	c := fake(t, "claude")
	for _, id := range []string{"../bad", "--resume", "native"} {
		c.SessionID = id
		if _, err := Open(t.Context(), c); err != ErrInvalid {
			t.Fatal(err)
		}
		if _, err := ReadHistory(t.Context(), c); err != ErrInvalid {
			t.Fatal(err)
		}
	}
	c.SessionID = "01234567-89ab-4cde-8123-456789abcdef"
	c.Env = append(c.Env, "EXPECTED="+c.SessionID)
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s.ID() != c.SessionID {
		t.Fatal(s.ID())
	}
	dir := filepath.Join(c.CWD, ".claude", "projects", regexp.MustCompile("[^a-zA-Z0-9]").ReplaceAllString(c.CWD, "-"))
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	row := object{"sessionId": c.SessionID, "type": "assistant", "message": object{"content": []object{{"type": "thinking", "thinking": "private"}, {"type": "text", "text": "history"}}}}
	data, _ := json.Marshal(row)
	for _, title := range []object{
		{"type": "custom-title", "sessionId": c.SessionID, "customTitle": "Claude project"},
		{"type": "ai-title", "sessionId": c.SessionID, "aiTitle": "Generated"},
		{"type": "custom-title", "sessionId": "other", "customTitle": "Wrong"},
	} {
		line, _ := json.Marshal(title)
		data = append(append(data, '\n'), line...)
	}
	if err = os.WriteFile(filepath.Join(dir, c.SessionID+".jsonl"), data, 0600); err != nil {
		t.Fatal(err)
	}
	hist, title, err := (Config{Harness: "claude", CWD: c.CWD, SessionID: c.SessionID, Env: []string{"HOME=" + c.CWD}}).ReadHistoryWithTitle(t.Context())
	if title == nil || *title != "Claude project" {
		t.Fatal(title, err)
	}
	if err != nil || len(hist) != 1 || hist[0].Text != "history" {
		t.Fatal(hist, err)
	}
	c.Env = append(c.Env, "LOSS=1")
	if _, err = Open(t.Context(), c); err != ErrSessionLost {
		t.Fatal(err)
	}
	c.SessionID = ""
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	c.Env = append(c.Env, "UNKNOWN_VERSION=1", "EXPECTED=", "LOSS=")
	s, err = Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if caps := s.Capabilities(); caps.Resume != Supported || caps.Proxy != Supported || caps.Steering != Unsupported {
		t.Fatal(caps)
	}
}

func claudeChild() {
	args := os.Args
	value := func(k string) string {
		i := slices.Index(args, k)
		if i < 0 || i+1 >= len(args) {
			return ""
		}
		return args[i+1]
	}
	if value("--input-format") != "stream-json" || value("--output-format") != "stream-json" || value("--permission-prompt-tool") != "stdio" {
		return
	}
	id := value("--session-id")
	if os.Getenv("READ_ONLY") != "" && !slices.Contains(os.Args, "--no-session-persistence") {
		return
	}
	if want := os.Getenv("EXPECTED"); want != "" {
		if value("--resume") != want {
			return
		}
		id = want
	}
	if id == "" {
		return
	}
	mode := value("--permission-mode")
	if mode == "manual" || mode == "" || os.Getenv("IGNORE_PERMISSION") != "" {
		mode = "default"
	}
	if os.Getenv("TEST_SETTINGS") != "" && (value("--model") != "alias" || value("--effort") != "low" || mode != "acceptEdits" || os.Getenv("ANTHROPIC_BASE_URL") != "http://127.0.0.1:4567/lease" || os.Getenv("ANTHROPIC_AUTH_TOKEN") != "") {
		return
	}
	d, w := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	d.UseNumber()
	result := func(text string) {
		w.Encode(object{"type": "result", "subtype": "success", "session_id": id, "result": text, "is_error": false, "stop_reason": "end_turn"})
	}
	for {
		var m object
		if d.Decode(&m) != nil || m["jsonrpc"] != nil {
			return
		}
		switch m["type"] {
		case "control_request":
			if os.Getenv("LOSS") != "" {
				w.Encode(object{"type": "result", "session_id": id, "startup_failure_reason": "resume_target_not_found", "is_error": true})
				return
			}
			v := "2.1.346"
			if os.Getenv("UNKNOWN_VERSION") != "" {
				v = "0.0.1"
			}
			w.Encode(object{"type": "control_response", "response": object{"request_id": m["request_id"], "subtype": "success", "response": object{"claude_code_version": v, "current_permission_mode": mode, "models": []object{{"value": "alias", "supportedEffortLevels": []string{"high"}}}}}})
			if child(m, "request")["subtype"] == "interrupt" {
				w.Encode(object{"type": "result", "session_id": id, "subtype": "error_during_execution", "terminal_reason": "aborted_streaming", "is_error": true})
			}
		case "control_response":
			r := child(m, "response")
			if r["request_id"] == "large" && child(child(r, "response"), "updatedInput")["id"] == json.Number("9007199254740993") {
				result("")
				continue
			}
			if r["request_id"] != "ask" || child(r, "response")["behavior"] != "deny" {
				return
			}
			result("")
		case "user":
			if os.Getenv("CORRELATE") != "" {
				w.Encode(m)
			}
			switch child(m, "message")["content"] {
			case "stream":
				for _, part := range []string{"世", "界🌎"} {
					w.Encode(object{"type": "stream_event", "session_id": id, "event": object{"type": "content_block_delta", "delta": object{"type": "text_delta", "text": part}}})
				}
				w.Encode(object{"type": "assistant", "session_id": id, "message": object{"content": []object{{"type": "text", "text": "世界🌎"}}}})
				result("世界🌎")
			case "message":
				w.Encode(object{"type": "assistant", "session_id": id, "message": object{"content": []object{{"type": "text", "text": "message"}}}})
				result("message")
			case "final":
				result("final")
			case "large":
				w.Encode(object{"type": "control_request", "request_id": "large", "request": object{"subtype": "can_use_tool", "input": object{"id": 9007199254740993}}})
			case "ask":
				w.Encode(object{"type": "control_request", "request_id": "ask", "request": object{"subtype": "can_use_tool", "tool_name": "Bash", "input": object{"command": "private"}}})
			case "thinking_delta", "input_json_delta":
				kind := str(child(m, "message"), "content")
				key := map[string]string{"thinking_delta": "thinking", "input_json_delta": "partial_json"}[kind]
				w.Encode(object{"type": "stream_event", "session_id": id, "event": object{"type": "content_block_delta", "delta": object{"type": kind, key: "private"}}})
				fallthrough
			case "reject":
				w.Encode(object{"type": "assistant", "session_id": id, "is_api_error_message": true, "message": object{"content": []object{{"type": "text", "text": "private"}}}})
				w.Encode(object{"type": "result", "session_id": id, "subtype": "success", "is_error": true, "api_error_status": 400, "result": "private"})
			default:
				return
			}
		default:
			return
		}
	}
}
