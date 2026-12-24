package harnesskit

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var claudeID = regexp.MustCompile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

type claudeState struct {
	dir      string
	init     chan object
	streamed bool
	hasText  bool
}

func (c Config) claudePermissionArgs(args []string) []string {
	if mode := claudePermissions[c.PermissionMode]; mode != "" {
		return append(args, "--permission-mode", mode)
	}
	return args
}

var claudePermissions = map[string]string{"ask": "manual", "deny": "dontAsk", "accept-edits": "acceptEdits", "full-access": "bypassPermissions"}

func (s *Session) claudeArgs(c Config, args []string) []string {
	s.claude = &claudeState{dir: claudeDir(c), init: make(chan object, 1)}
	if s.id == "" {
		var b [16]byte
		rand.Read(b[:])
		b[6] = b[6]&15 | 64
		b[8] = b[8]&63 | 128
		s.id = fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		args = append(args, "--session-id", s.id)
	} else {
		args = append(args, "--resume", s.id)
	}
	if c.discovery {
		args = append(args, "--no-session-persistence")
	}
	if c.Model != "" {
		args = append(args, "--model", c.Model)
	}
	if c.Effort != "" {
		args = append(args, "--effort", c.Effort)
	}
	args = c.claudePermissionArgs(args)
	if c.Proxy != nil {
		args = append(args, "--setting-sources", "")
	}
	return c.claudeMCP(args)
}

func (s *Session) sendClaude(text string) error {
	s.claude.streamed = false
	s.claude.hasText = false
	return s.write(object{"type": "user", "session_id": s.id, "message": object{"role": "user", "content": text}})
}

func (s *Session) claudeControl(kind, id string) error {
	req := object{"subtype": kind}
	if kind == "initialize" {
		req["canUseTool"] = true
	}
	return s.write(object{"type": "control_request", "request_id": id, "request": req})
}

func (s *Session) openClaude(ctx context.Context, c Config) error {
	s.mu.Lock()
	err := s.claudeControl("initialize", "init")
	s.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(timeout):
		return context.DeadlineExceeded
	case m := <-s.claude.init:
		if m == nil {
			return ErrClosed
		}
		if m["startup_failure_reason"] == "resume_target_not_found" && c.SessionID != "" && m["session_id"] == s.id {
			return ErrSessionLost
		}
		if m["subtype"] != "success" || m["request_id"] != "init" || child(m, "response") == nil {
			return ErrRejected
		}
		r := child(m, "response")
		caps := &s.caps
		caps.Version = str(r, "claude_code_version")
		if err := c.checkPermissions(caps); err != nil {
			return err
		}
		caps.PermissionMode = cmp.Or(c.PermissionMode, "default")
		if caps.Version != verifiedVersion["claude"] {
			if c.Proxy != nil || c.SessionID != "" || c.Effort != "" || c.Model != "" {
				return ErrUnsupported
			}
			return nil
		}
		expected := claudePermissions[c.PermissionMode]
		if expected == "manual" {
			expected = "default"
		}
		if expected != "" && str(r, "current_permission_mode") != expected {
			return ErrRejected
		}
		caps.Model, caps.Effort = c.Model, c.Effort
		s.mu.Lock()
		caps.Resume, caps.History, caps.Permissions = Supported, support(s.claude.dir != ""), Supported
		s.mu.Unlock()
		if c.Proxy != nil {
			caps.Proxy = Supported
		}
		claudeModels(caps, list(r, "models"))
		return nil
	}
}

func claudeModels(caps *Capabilities, models []object) {
	model, effort := caps.Fields["model"], caps.Fields["effort"]
	for _, m := range models {
		value, resolved := str(m, "value"), str(m, "resolvedModel")
		if value == "" {
			continue
		}
		model.Values = append(model.Values, value)
		if value == "default" {
			model.Default = resolved
		}
		if value == caps.Model || resolved == caps.Model && caps.Model != "" || value == "default" && caps.Model == "" {
			levels, _ := m["supportedEffortLevels"].([]any)
			effort.Values = nil
			for _, level := range levels {
				if v, ok := level.(string); ok {
					effort.Values = append(effort.Values, v)
				}
			}
		}
	}
	caps.Fields["model"], caps.Fields["effort"] = model, effort
}

func (s *Session) claudeFrame(line []byte) bool {
	var m object
	if !decodeLine(line, &m) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id := str(m, "session_id"); id != "" && id != s.id {
		return false
	}
	switch m["type"] {
	case "control_response":
		r := child(m, "response")
		if s.cancelling && r["request_id"] == s.turn && r["subtype"] != "success" {
			return false
		}
		if r["request_id"] == "init" {
			select {
			case s.claude.init <- r:
			default:
				return false
			}
		}
	case "control_request":
		return s.claudeAsk(m)
	case "control_cancel_request":
		for id, p := range s.permissions {
			if string(p.id) == str(m, "request_id") {
				delete(s.permissions, id)
			}
		}
	case "result":
		if s.turn == "" {
			select {
			case s.claude.init <- m:
			default:
				return false
			}
			return false
		}
		s.claudeDone(m)
	case "stream_event", "assistant", "user":
		if s.turn != "" && m["parent_tool_use_id"] == nil {
			s.claudeMessage(m)
		}
	}
	return true
}

func (s *Session) claudeMessage(m object) {
	if m["type"] == "stream_event" {
		d := child(child(m, "event"), "delta")
		if d["type"] == "thinking_delta" || d["type"] == "input_json_delta" {
			s.progressed = true
			return
		}
		if text := str(d, "text"); d["type"] == "text_delta" && text != "" {
			s.claude.streamed, s.claude.hasText = true, true
			s.emit(Event{Kind: "delta", Text: text})
		}
		return
	}
	for _, e := range claudeEvents(m) {
		if e.Kind == "user" {
			continue
		}
		if e.Kind == "delta" {
			// Claude repeats the completed block before content_block_stop.
			if s.claude.streamed {
				s.claude.streamed = false
				continue
			}
			if e.Text == "" {
				continue
			}
			s.claude.hasText = true
		}
		s.emit(e)
	}
}

func (s *Session) claudeDone(m object) {
	switch {
	case s.cancelling && m["is_error"] == true && m["terminal_reason"] == "aborted_streaming":
		s.finish("done", "cancelled")
	case m["is_error"] != false || m["subtype"] != "success":
		status := "uncertain"
		if s.progressed {
			status = "failed"
		} else if m["api_error_status"] == json.Number("400") {
			status = "rejected"
		}
		s.finish("error", status)
	default:
		if text := str(m, "result"); !s.claude.hasText && text != "" {
			s.emit(Event{Kind: "delta", Text: text})
		}
		reason := "end_turn"
		switch m["stop_reason"] {
		case "refusal", "max_tokens":
			reason = str(m, "stop_reason")
		}
		s.finish("done", reason)
	}
}

func (s *Session) claudeAsk(m object) bool {
	r := child(m, "request")
	id := str(m, "request_id")
	if id == "" {
		return false
	}
	p := approval{id: []byte(id), options: map[string]string{"allow": "allow", "deny": "deny"}, input: child(r, "input")}
	if s.turn == "" || s.cancelling || s.caps.Permissions != Supported || r["subtype"] != "can_use_tool" {
		return s.claudeRespond(p, "deny") == nil
	}
	action := "tool"
	switch r["tool_name"] {
	case "Bash":
		action = "execute"
	case "Write", "Edit":
		action = "edit"
	case "Read":
		action = "read"
	}
	if !s.ask(p, Event{ItemID: str(r, "tool_use_id"), Category: action, Detail: permissionDetail(p.input)}) {
		return s.claudeRespond(p, "deny") == nil
	}
	return true
}

func (s *Session) claudeRespond(p approval, choice string) error {
	result := object{"behavior": choice}
	if choice == "allow" {
		result["updatedInput"] = p.input
	} else {
		result["message"] = "Denied"
	}
	return s.write(object{"type": "control_response", "response": object{"subtype": "success", "request_id": string(p.id), "response": result}})
}

func claudeEvents(m object) []Event {
	msg := child(m, "message")
	if m["is_api_error_message"] == true || m["isApiErrorMessage"] == true || msg["model"] == "<synthetic>" || m["isSidechain"] == true || m["isMeta"] == true {
		return nil
	}
	kind := "delta"
	if m["type"] == "user" {
		kind = "user"
		if text := str(msg, "content"); text != "" {
			return []Event{{Kind: kind, Text: text}}
		}
	} else if m["type"] != "assistant" {
		return nil
	}
	var events []Event
	for _, part := range list(msg, "content") {
		switch part["type"] {
		case "text":
			events = append(events, Event{Kind: kind, Text: str(part, "text")})
		case "tool_use":
			e := Event{Kind: "tool", ItemID: str(part, "id")}
			switch name := str(part, "name"); name {
			case "Read", "Write", "Edit", "MultiEdit", "Bash", "Glob", "Grep", "WebFetch", "WebSearch", "TodoWrite", "Agent", "Task", "NotebookEdit":
				e.Text = name
				e.setToolInput(child(part, "input"))
			default:
				if strings.HasPrefix(name, "mcp__") {
					e.Detail = toolName(name)
					e.Call = toolCall(e.Detail, child(part, "input"))
				}
			}
			events = append(events, e)
		case "tool_result":
			e := Event{Kind: "result", ItemID: str(part, "tool_use_id")}
			if part["is_error"] == true {
				e.Status = "failed"
			} else if part["is_error"] == false {
				e.Status = "completed"
			}
			events = append(events, e)
		}
	}
	return events
}

// shortcut: Claude uses hashed names for very long paths, extend when that mapping is verified.
var projectChar = regexp.MustCompile("[^a-zA-Z0-9]")

func claudeDir(c Config) string {
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	var home, dir string
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME":
			home = v
		case "CLAUDE_CONFIG_DIR":
			dir = v
		}
	}
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	cwd, err := filepath.EvalSymlinks(c.CWD)
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, "projects", projectChar.ReplaceAllString(cwd, "-"))
}

func claudeHistory(ctx context.Context, dir, id string) ([]Event, *string, error) {
	if dir == "" {
		return nil, nil, ErrUnsupported
	}
	f, err := os.OpenInRoot(dir, id+".jsonl")
	if err != nil {
		return nil, nil, ErrClosed
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, maxFrame)
	var events []Event
	var custom, generated *string
	for scan.Scan() {
		if err = ctx.Err(); err != nil {
			return nil, nil, err
		}
		var m object
		if !decodeLine(scan.Bytes(), &m) {
			return nil, nil, ErrClosed
		}
		if m["sessionId"] != id {
			continue
		}
		switch m["type"] {
		case "custom-title":
			custom = nativeTitle(m, "customTitle")
		case "ai-title":
			generated = nativeTitle(m, "aiTitle")
		}
		for _, e := range claudeEvents(m) {
			e.SessionID = id
			e.Seq = uint64(len(events) + 1)
			events = append(events, e)
		}
	}
	if scan.Err() != nil {
		return nil, nil, ErrClosed
	}
	if custom != nil {
		return events, custom, nil
	}
	return events, generated, nil
}
