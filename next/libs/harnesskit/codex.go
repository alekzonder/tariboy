package harnesskit

import (
	"context"
	"slices"
	"strings"
)

func (s *Session) initCodex(ctx context.Context, c Config) error {
	r, err := s.call(ctx, "initialize", object{"clientInfo": object{"name": "tariboy", "version": "1.0.0"}})
	if err != nil {
		return err
	}
	version, _, _ := strings.Cut(str(r, "userAgent"), " ")
	_, s.caps.Version, _ = strings.Cut(version, "/")
	if c.Proxy != nil && verifiedVersion[c.Harness] != s.caps.Version {
		return ErrUnsupported
	}
	s.mu.Lock()
	err = s.write(object{"method": "initialized", "params": object{}})
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if s.caps.Version == verifiedVersion["codex"] {
		s.caps.History = Supported
	}
	return nil
}
func (s *Session) openCodex(ctx context.Context, c Config) error {
	if err := s.initCodex(ctx, c); err != nil {
		return err
	}
	p := object{"cwd": c.CWD}
	if c.Model != "" {
		p["model"] = c.Model
	}
	if c.Proxy != nil {
		p["modelProvider"] = "tariboy"
		p["config"] = object{"model_providers": object{"tariboy": object{"name": "Tariboy", "wire_api": "responses", "base_url": c.Proxy.BaseURL, "env_key": "OPENAI_API_KEY"}}}
	}
	if sandbox, ok := c.HarnessOptions["sandbox"]; ok {
		p["sandbox"] = sandbox
	}
	switch c.PermissionMode {
	case "yolo":
		p["sandbox"] = "danger-full-access"
		p["approvalPolicy"] = "never"
	case "approve-for-me":
		p["sandbox"] = "workspace-write"
		p["approvalPolicy"] = "on-request"
		p["approvalsReviewer"] = "auto_review"
	case "":
	default:
		p["approvalPolicy"] = c.PermissionMode
	}
	method := "thread/start"
	if c.SessionID != "" {
		method = "thread/resume"
		p["threadId"] = c.SessionID
	}
	r, err := s.call(ctx, method, p)
	if err != nil {
		return err
	}
	return s.confirmCodex(ctx, c, p, r)
}

func (s *Session) confirmCodex(ctx context.Context, c Config, p, r object) error {
	thread := child(r, "thread")
	id := str(thread, "id")
	if id == "" || c.SessionID != "" && id != c.SessionID {
		return ErrRejected
	}
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
	if c.Proxy != nil {
		if str(r, "modelProvider") != "tariboy" && str(thread, "modelProvider") != "tariboy" {
			return ErrRejected
		}
		s.caps.Proxy = Supported
	}
	s.caps.Model = str(r, "model")
	if c.Model != "" && s.caps.Model != c.Model {
		return ErrRejected
	}
	s.caps.PermissionMode = c.PermissionMode
	if c.PermissionMode == "" {
		s.caps.PermissionMode = str(r, "approvalPolicy")
	}
	if c.PermissionMode == "approve-for-me" && str(r, "approvalsReviewer") != "auto_review" {
		return ErrUnsupported
	}
	if policy, ok := p["approvalPolicy"]; ok && policy != r["approvalPolicy"] {
		return ErrUnsupported
	}
	if sandbox, ok := p["sandbox"].(string); ok {
		expected := map[string]string{"read-only": "readOnly", "workspace-write": "workspaceWrite", "danger-full-access": "dangerFullAccess"}
		if str(child(r, "sandbox"), "type") != expected[sandbox] {
			return ErrUnsupported
		}
	}
	if c.Effort != "" {
		if err := s.checkEffort(ctx, c.Effort); err != nil {
			return err
		}
	}
	s.caps.Effort = c.Effort
	if s.caps.Version != verifiedVersion["codex"] {
		return nil
	}
	s.caps.Resume = Supported
	s.caps.Steering = Supported
	s.caps.Permissions = Supported
	return nil
}

func (s *Session) codexUpdate(f frame) {
	p := f.Params
	if str(p, "threadId") != s.id || s.turn == "" {
		return
	}
	if f.Method == "turn/completed" {
		t := child(p, "turn")
		if str(t, "id") != s.turn {
			return
		}
		switch status := str(t, "status"); status {
		case "completed", "interrupted":
			s.finish("done", status)
		default:
			s.finish("error", "failed")
		}
		return
	}
	if str(p, "turnId") != s.turn {
		return
	}
	switch f.Method {
	case "item/agentMessage/delta":
		s.emit(Event{Kind: "delta", Text: str(p, "delta"), ItemID: str(p, "itemId")})
	case "turn/plan/updated":
		for _, item := range list(p, "plan") {
			s.emit(Event{Kind: "plan", Text: str(item, "step"), Status: str(item, "status")})
		}
	case "item/started", "item/completed":
		e := codexItem(child(p, "item"))
		if e.Kind == "tool" {
			if f.Method == "item/completed" {
				e.Kind = "result"
			}
			s.emit(e)
		}
	}
}

func codexItem(item object) Event {
	e := Event{ItemID: str(item, "id")}
	switch str(item, "type") {
	case "userMessage":
		e.Kind = "user"
		for _, c := range list(item, "content") {
			if c["type"] == "text" {
				e.Text += str(c, "text")
			}
		}
	case "agentMessage":
		e.Kind = "message"
		e.Text = str(item, "text")
	case "plan":
		e.Kind = "plan"
		e.Text = str(item, "text")
	case "commandExecution", "fileChange", "mcpToolCall", "dynamicToolCall", "webSearch", "collabAgentToolCall":
		e.Kind = "tool"
		e.Status = str(item, "status")
	}
	return e
}

func (s *Session) codexHistory(ctx context.Context) ([]Event, error) {
	p := object{"threadId": s.id, "sortDirection": "asc"}
	var events []Event
	for {
		r, err := s.call(ctx, "thread/items/list", p)
		if err != nil {
			return nil, err
		}
		if _, ok := r["data"].([]any); !ok {
			return nil, ErrUnsupported
		}
		for _, row := range list(r, "data") {
			e := codexItem(child(row, "item"))
			if e.Kind == "" {
				continue
			}
			e.SessionID = s.id
			e.RequestID = str(row, "turnId")
			e.Seq = uint64(len(events)) + 1
			events = append(events, e)
		}
		cursor := str(r, "nextCursor")
		if cursor == "" {
			return events, nil
		}
		if cursor == p["cursor"] {
			return nil, ErrRejected
		}
		p["cursor"] = cursor
	}
}

func (s *Session) checkEffort(ctx context.Context, effort string) error {
	p := object{"includeHidden": true}
	for {
		r, err := s.call(ctx, "model/list", p)
		if err != nil {
			return err
		}
		for _, model := range list(r, "data") {
			if str(model, "model") != s.caps.Model {
				continue
			}
			field := Field{Type: "string", ModelDependent: true, Default: str(model, "defaultReasoningEffort")}
			for _, level := range list(model, "supportedReasoningEfforts") {
				field.Values = append(field.Values, str(level, "reasoningEffort"))
			}
			if !slices.Contains(field.Values, effort) {
				return ErrUnsupported
			}
			s.caps.Fields["effort"] = field
			return nil
		}
		cursor := str(r, "nextCursor")
		if cursor == "" || p["cursor"] == cursor {
			return ErrUnsupported
		}
		p["cursor"] = cursor
	}
}
