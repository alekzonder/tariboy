package harnesskit

import (
	"context"
	"encoding/json"
	"strings"
)

func (s *Session) acpParams(mcp []MCPServer) object {
	servers := make([]object, 0, len(mcp))
	for _, server := range mcp {
		servers = append(servers, object{"name": server.nativeName(), "command": server.Command, "args": server.args(), "env": []object{}})
	}
	p := object{"cwd": s.cwd, "mcpServers": servers}
	if s.id != "" {
		p["sessionId"] = s.id
	}
	return p
}
func support(ok bool) Support {
	if ok {
		return Supported
	}
	return Unsupported
}

func (s *Session) initACP(ctx context.Context, c Config) (bool, error) {
	r, err := s.call(ctx, "initialize", object{"protocolVersion": 1, "clientCapabilities": object{}})
	if err != nil {
		return false, err
	}
	if r["protocolVersion"] != json.Number("1") {
		return false, ErrUnsupported
	}
	caps := child(r, "agentCapabilities")
	load := caps["loadSession"] == true
	resume := child(child(caps, "sessionCapabilities"), "resume") != nil
	s.caps.Version = str(child(r, "agentInfo"), "version")
	if c.Proxy != nil && verifiedVersion[c.Harness] != s.caps.Version {
		return false, ErrUnsupported
	}
	s.listTitles = child(child(caps, "sessionCapabilities"), "list") != nil
	s.caps.Resume = support(load || resume)
	s.caps.History = support(load)
	s.caps.Permissions = Supported
	s.caps.Steering = support(child(child(r, "_meta"), "steering")["supported"] == true)
	return resume, nil
}
func (s *Session) openACP(ctx context.Context, c Config) error {
	resume, err := s.initACP(ctx, c)
	if err != nil {
		return err
	}
	method := "session/new"
	if c.SessionID != "" {
		switch {
		case resume:
			method = "session/resume"
		case s.caps.History == Supported:
			method = "session/load"
		default:
			return ErrUnsupported
		}
	}
	r, err := s.call(ctx, method, s.acpParams(c.MCP))
	if err != nil {
		return err
	}
	id := str(r, "sessionId")
	if id == "" {
		id = c.SessionID
	}
	if id == "" || c.SessionID != "" && id != c.SessionID {
		return ErrRejected
	}
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
	if err = s.configureACP(ctx, c, r); err != nil {
		return err
	}
	if c.Proxy != nil {
		s.caps.Proxy = Supported
	}
	return nil
}

func option(r object, name string) object {
	for _, o := range list(r, "configOptions") {
		id := str(o, "id")
		if id == name || str(o, "category") == name || name == "effort" && (id == "thought_level" || id == "reasoning_effort" || str(o, "category") == "thought_level") {
			return o
		}
	}
	return nil
}

func (s *Session) configureACP(ctx context.Context, c Config, r object) error {
	model := c.Model
	if c.Harness == "opencode" && c.Proxy != nil {
		model = "tariboy/" + model
	}
	// ACP agent modes (e.g. plan/build) are not permission policies.
	s.caps.PermissionMode = "default"
	for _, field := range []struct {
		name, value string
		actual      *string
	}{
		{"model", model, &s.caps.Model}, {"effort", c.Effort, &s.caps.Effort},
	} {
		o := option(r, field.name)
		spec := Field{Support: support(o != nil), Type: "string", Default: str(o, "currentValue"), ModelDependent: field.name == "effort"}
		for _, v := range list(o, "options") {
			if val := str(v, "value"); val != "" {
				spec.Values = append(spec.Values, val)
			}
			for _, item := range list(v, "options") {
				spec.Values = append(spec.Values, str(item, "value"))
			}
		}
		s.caps.Fields[field.name] = spec
		*field.actual = spec.Default
		if field.value == "" || field.value == spec.Default {
			continue
		}
		if str(o, "id") == "" {
			return ErrUnsupported
		}
		updated, err := s.call(ctx, "session/set_config_option", object{"sessionId": s.id, "configId": o["id"], "value": field.value})
		if err != nil {
			return err
		}
		if str(option(updated, field.name), "currentValue") != field.value {
			return ErrRejected
		}
		r = updated
		*field.actual = field.value
	}
	return nil
}

func (s *Session) acpDone(f frame) {
	switch reason := str(f.Result, "stopReason"); reason {
	case "end_turn", "max_tokens", "max_turn_requests", "refusal", "cancelled":
		s.finish("done", reason)
		if s.listTitles && s.title == nil && !s.iteration {
			s.listTitles = false
			go s.lookupTitle(context.Background())
		}
	default:
		status := "uncertain"
		if s.progressed {
			status = "failed"
		} else if f.Error != nil {
			switch f.Error.Code {
			case -32600, -32601, -32602:
				status = "rejected"
			}
		}
		s.finish("error", status)
	}
}

func (s *Session) suppressACPChunk(id string) bool {
	if s.loading || s.turn == "" {
		return false
	}
	if id == "" {
		return s.suppressACPEcho
	}
	// A steer can change the default while an earlier message is still streaming.
	if suppress, known := s.acpEchoSuppressed[id]; known {
		return suppress
	}
	if s.acpEchoSuppressed == nil {
		s.acpEchoSuppressed = make(map[string]bool)
	}
	s.acpEchoSuppressed[id] = s.suppressACPEcho
	return s.suppressACPEcho
}

func (s *Session) acpUpdate(u object) {
	e := Event{ItemID: str(u, "messageId")}
	switch str(u, "sessionUpdate") {
	case "session_info_update":
		if title := nativeTitle(u, "title"); title != nil {
			s.title = title
		}
		return
	case "agent_thought_chunk":
		s.progressed = true
		return
	case "agent_message_chunk", "user_message_chunk":
		if u["sessionUpdate"] == "agent_message_chunk" {
			s.progressed = true
			e.Kind = "delta"
		} else {
			if s.suppressACPChunk(e.ItemID) {
				return
			}
			e.Kind = "user"
		}
		c := child(u, "content")
		if str(c, "type") != "text" {
			return
		}
		e.Text = str(c, "text")
	case "tool_call", "tool_call_update":
		e.Kind = "tool"
		switch kind := str(u, "kind"); kind {
		case "read", "edit", "delete", "move", "search", "execute", "fetch", "switch_mode":
			e.Text = kind
		}
		e.setToolInput(child(u, "rawInput"))
		// OpenCode reports calls inside execute as structured metadata on completion.
		var calls []string
		for _, call := range list(child(child(u, "rawOutput"), "metadata"), "toolCalls") {
			name := toolName(str(call, "tool"))
			if !strings.Contains(name, ".") {
				continue
			}
			if text := toolCall(name, child(call, "input")); text != "" {
				calls = append(calls, text)
			}
		}
		e.Call = strings.Join(calls, "\n")
		if e.Detail == "" {
			e.Detail = toolPaths(list(u, "locations"))
		}
		e.ItemID = str(u, "toolCallId")
		e.Status = str(u, "status")
		if e.Status == "completed" || e.Status == "failed" {
			e.Kind = "result"
		}
	case "plan":
		for _, entry := range list(u, "entries") {
			s.emit(Event{Kind: "plan", Text: str(entry, "content"), Status: str(entry, "status")})
		}
		return
	default:
		return
	}
	s.emit(e)
}

var acpChoices = map[string]string{
	"allow_once": "allow", "reject_once": "deny",
	"allow_always": "allow_always", "reject_always": "deny_always",
}

func (s *Session) acpPermission(f frame) bool {
	if f.Method != "session/request_permission" || str(f.Params, "sessionId") != s.id {
		return false
	}
	choices := map[string]string{}
	seen := map[string]bool{}
	for _, o := range list(f.Params, "options") {
		id := str(o, "optionId")
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
		choice := acpChoices[str(o, "kind")]
		if choice != "" {
			if choices[choice] != "" {
				return false
			}
			choices[choice] = id
		}
	}
	// Cancellation is a protocol outcome, never an operator's rejection option.
	if len(choices) == 0 || s.iteration && choices["deny"] == "" {
		return s.write(object{"id": f.ID, "result": object{"outcome": object{"outcome": "cancelled"}}}) == nil
	}
	tool := child(f.Params, "toolCall")
	e := Event{ItemID: str(tool, "toolCallId"), Category: "tool", Detail: permissionDetail(child(tool, "rawInput"))}
	switch kind := str(tool, "kind"); kind {
	case "read", "edit", "delete", "move", "search", "execute", "fetch", "switch_mode":
		e.Category = kind
	}
	if e.Detail == "" {
		e.Detail = toolPaths(list(tool, "locations"))
	}
	s.ask(approval{id: f.ID, options: choices}, e)
	return true
}
