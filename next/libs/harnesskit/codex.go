package harnesskit

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func (s *Session) initCodex(ctx context.Context) error {
	r, err := s.call(ctx, "initialize", object{"clientInfo": object{"name": "tariboy", "version": "1.0.0"}})
	if err != nil {
		return err
	}
	version, _, _ := strings.Cut(str(r, "userAgent"), " ")
	_, s.caps.Version, _ = strings.Cut(version, "/")
	s.mu.Lock()
	err = s.write(object{"method": "initialized", "params": object{}})
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.caps.History = Supported
	return nil
}
func (s *Session) openCodex(ctx context.Context, c Config) error {
	if err := s.initCodex(ctx); err != nil {
		return err
	}
	if err := s.configureCodexSkills(ctx, c); err != nil {
		return err
	}
	p := object{"cwd": c.CWD}
	if c.Model != "" {
		p["model"] = c.Model
	}
	config := object{}
	if c.Proxy != nil {
		p["modelProvider"] = "tariboy"
		provider := object{"name": "Tariboy", "wire_api": "responses", "base_url": c.Proxy.BaseURL}
		if c.nativeProxy() {
			provider["requires_openai_auth"] = true
		} else {
			provider["env_key"] = "OPENAI_API_KEY"
		}
		if c.codexWebSockets() {
			provider["supports_websockets"] = true
		}
		config["model_providers"] = object{"tariboy": provider}
	}
	if len(c.MCP) > 0 {
		config["mcp_servers"] = c.mcpServers()
	}
	if len(config) > 0 {
		p["config"] = config
	}
	if sandbox, ok := c.HarnessOptions["sandbox"]; ok {
		p["sandbox"] = sandbox
	}
	switch c.PermissionMode {
	case "full-access":
		p["sandbox"] = "danger-full-access"
		p["approvalPolicy"] = "never"
	case "ask", "auto-review":
		p["sandbox"] = "workspace-write"
		p["approvalPolicy"] = "on-request"
		p["approvalsReviewer"] = "user"
		if c.PermissionMode == "auto-review" {
			p["approvalsReviewer"] = "auto_review"
		}
	case "deny", "read-only":
		p["approvalPolicy"] = "never"
		p["sandbox"] = "workspace-write"
		if c.PermissionMode == "read-only" {
			p["sandbox"] = "read-only"
		}
	}
	method := "thread/start"
	if c.SessionID != "" {
		method = "thread/resume"
		p["threadId"] = c.SessionID
	} else if c.ForkSessionID != "" {
		if s.caps.Fork != Supported {
			return ErrUnsupported
		}
		method = "thread/fork"
		p["threadId"] = c.ForkSessionID
	}
	r, err := s.call(ctx, method, p)
	if err != nil {
		return err
	}
	if err := s.confirmCodex(c, p, r); err != nil {
		return err
	}
	if method == "thread/start" && !s.iteration && c.Proxy != nil && s.caps.Model != "" {
		s.mu.Lock()
		s.autoTitle = &codexTitle{providers: child(config, "model_providers"), model: s.caps.Model}
		s.mu.Unlock()
	}
	return nil
}

func sameDirectory(requested, actual string) bool {
	if filepath.Clean(requested) == filepath.Clean(actual) {
		return true
	}
	want, err := os.Stat(requested)
	if err != nil {
		return false
	}
	got, err := os.Stat(actual)
	return err == nil && os.SameFile(want, got)
}

func confirmsCodexProxy(selected, recorded string) bool {
	if selected == "" {
		return recorded == "tariboy"
	}
	return selected == "tariboy" && (recorded == "" || recorded == selected)
}

func (s *Session) confirmCodex(c Config, p, r object) error {
	thread := child(r, "thread")
	id := str(thread, "id")
	if !validCodexID(id) || id == c.ForkSessionID || c.SessionID != "" && id != c.SessionID {
		return ErrRejected
	}
	if cwd := str(r, "cwd"); (c.SessionID != "" || c.ForkSessionID != "") && cwd != "" && !sameDirectory(c.CWD, cwd) {
		return ErrRejected
	}
	s.mu.Lock()
	s.id = id
	if s.title == nil {
		s.title = nativeTitle(thread, "name")
	}
	s.configuredModel = c.Model
	s.mu.Unlock()
	if c.Proxy != nil {
		if !confirmsCodexProxy(str(r, "modelProvider"), str(thread, "modelProvider")) {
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
		s.caps.PermissionMode = "default"
	}
	if reviewer, ok := p["approvalsReviewer"]; ok && str(r, "approvalsReviewer") != reviewer {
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
	s.caps.Effort = c.Effort
	s.caps.Resume = Supported
	s.caps.Steering = Supported
	if str(r, "approvalPolicy") != "" {
		s.caps.Permissions = Supported
	}
	return nil
}

const codexModelNotFound = "model_not_found"

var codexModelError = regexp.MustCompile(`^The '(gpt-[0-9]+([.][0-9]+)?(-[a-z0-9]+)*)' model is not supported when using Codex with a ChatGPT account[.]$`)

// CodexErrorModel returns the model only for a safe, recognized diagnostic.
func CodexErrorModel(message string) string {
	if len(message) <= 1024 {
		if match := codexModelError.FindStringSubmatch(message); match != nil && len(match[1]) <= 128 {
			return match[1]
		}
	}
	return ""
}

func codexErrorCode(failure object) string {
	switch reason := str(failure, "codexErrorInfo"); reason {
	case "modelNotFound":
		return codexModelNotFound
	case "contextWindowExceeded", "unauthorized", "usageLimitExceeded":
		return reason
	}
	return ""
}

// A failed turn has no separate item in thread/turns/list.
func codexTurnError(turn, code string) Event {
	e := Event{Kind: "error", Status: "failed", Detail: code, ItemID: "error/" + turn}
	switch code {
	case codexModelNotFound:
		e.Text = "Selected model unavailable. Choose a different model and retry."
	case "contextWindowExceeded":
		e.Text = "Conversation exceeds the model context window. Shorten the input or start a new thread."
	case "unauthorized":
		e.Text = "Provider authorization failed. Check credentials or sign in again."
	case "usageLimitExceeded":
		e.Text = "Provider usage limit reached. Check the quota before retrying."
	default:
		e.Text = "Check model settings and provider access before retrying."
	}
	return e
}

func (s *Session) codexFailure(e object) {
	s.errorCode, s.errorMessage = codexErrorCode(e), ""
	if s.errorCode != codexModelNotFound {
		return
	}
	message := str(e, "message")
	if s.configuredModel != "" && CodexErrorModel(message) == s.configuredModel {
		s.errorMessage = message
	}
}

func (s *Session) codexUpdate(f frame) {
	p := f.Params
	if s.id == "" || str(p, "threadId") != s.id {
		if job := s.autoTitle; job != nil && job.turn != "" && str(p, "threadId") == job.id {
			s.codexTitleUpdate(job, f)
		}
		return
	}
	if f.Method == "thread/name/updated" {
		if title := nativeTitle(p, "threadName"); title != nil {
			s.title = title
		}
		return
	}
	if s.turn == "" {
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
			s.refreshTitleLocked()
		default:
			if status != "failed" || s.cancelling {
				s.codexFailure(nil)
			} else if failure := child(t, "error"); failure != nil {
				s.codexFailure(failure)
			}
			s.finish("error", "failed")
		}
		return
	}
	if str(p, "turnId") != s.turn {
		return
	}
	switch f.Method {
	case "error":
		if p["willRetry"] == false {
			s.codexFailure(child(p, "error"))
		} else {
			s.codexFailure(nil)
		}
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

func codexPromptItem(turn object) string {
	for _, item := range list(turn, "items") {
		if str(item, "type") == "userMessage" {
			return str(item, "id")
		}
	}
	return ""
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
		e.Text = str(item, "type")
		e.Status = str(item, "status")
		if d, ok := item["durationMs"].(json.Number); ok {
			if ms, err := d.Int64(); err == nil && ms >= 0 {
				e.DurationMS = &ms
			}
		}
		switch e.Text {
		case "commandExecution":
			e.setCommand(str(item, "command"))
			e.OutputPreview = commandOutput(str(item, "aggregatedOutput"))
			code, _ := item["exitCode"].(json.Number)
			if n, err := strconv.Atoi(code.String()); err == nil {
				e.ExitCode = &n
			}
		case "fileChange":
			e.Detail = toolPaths(list(item, "changes"))
		case "mcpToolCall", "dynamicToolCall", "collabAgentToolCall":
			e.Detail = toolName(str(item, "tool"))
			if server := toolName(str(item, "server")); server != "" && e.Detail != "" {
				e.Detail = server + "." + e.Detail
			}
			if e.Text == "mcpToolCall" {
				e.Call = toolCall(e.Detail, child(item, "arguments"))
			}
		}
	}
	return e
}

func (s *Session) codexHistory(ctx context.Context) ([]Event, error) {
	p := object{"threadId": s.id, "sortDirection": "asc", "itemsView": "full"}
	method := "thread/turns/list"
	var events []Event
	add := func(turn string, e Event) {
		if e.Kind == "" {
			return
		}
		e.SessionID = s.id
		e.RequestID = turn
		e.Seq = uint64(len(events)) + 1
		events = append(events, e)
	}
	for {
		r, err := s.call(ctx, method, p)
		if err == ErrUnsupported && method == "thread/turns/list" && p["cursor"] == nil {
			method = "thread/items/list"
			delete(p, "itemsView")
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, ok := r["data"].([]any); !ok {
			return nil, ErrUnsupported
		}
		for _, row := range list(r, "data") {
			if method == "thread/items/list" {
				add(str(row, "turnId"), codexItem(child(row, "item")))
				continue
			}
			if _, ok := row["items"].([]any); !ok || str(row, "id") == "" {
				return nil, ErrUnsupported
			}
			turn := str(row, "id")
			for _, item := range list(row, "items") {
				add(turn, codexItem(item))
			}
			if str(row, "status") == "failed" {
				add(turn, codexTurnError(turn, codexErrorCode(child(row, "error"))))
			}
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

func (s *Session) codexPermission(f frame) bool {
	p := f.Params
	if str(p, "threadId") != s.id || str(p, "turnId") != s.turn {
		return false
	}
	e := Event{ItemID: str(p, "itemId")}
	switch f.Method {
	case "item/commandExecution/requestApproval":
		e.Category, e.Detail = "execute", permissionDetail(p)
	case "item/fileChange/requestApproval":
		e.Category, e.Detail = "edit", permissionDetail(object{"path": p["grantRoot"]})
	default:
		return false
	}
	choices := map[string]string{"allow": "accept", "deny": "decline"}
	if raw := p["availableDecisions"]; raw != nil {
		clear(choices)
		decisions, _ := raw.([]any)
		for _, decision := range decisions {
			switch decision {
			case "accept":
				choices["allow"] = "accept"
			case "acceptForSession":
				choices["allow_session"] = "acceptForSession"
			case "decline":
				choices["deny"] = "decline"
			case "cancel":
				choices["cancel"] = "cancel"
			}
		}
		if len(choices) == 0 {
			return false
		}
	}
	return s.ask(approval{id: f.ID, options: choices}, e)
}
