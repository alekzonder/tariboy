package harnesskit

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type approvalWire struct{ bytes.Buffer }

func (*approvalWire) Close() error { return nil }

func approvalSession() (*Session, *approvalWire) {
	wire := &approvalWire{}
	return &Session{
		life: lifecycle{state: "running"}, id: "native", turn: "turn", stdin: wire,
		permissions: map[string]approval{}, events: make(chan Event, 4),
	}, wire
}

func TestPendingPermissionResponses(t *testing.T) {
	s, wire := approvalSession()
	request := func(id, kind, value string, tool object) Event {
		t.Helper()
		f := frame{ID: json.RawMessage(id), Method: "session/request_permission", Params: object{
			"sessionId": "native", "toolCall": tool, "options": []any{
				object{"kind": kind, "optionId": value, "name": "private name"},
				object{"kind": "unknown", "optionId": "private extra"},
			},
		}}
		if !s.dispatch(f) {
			t.Fatal("request rejected")
		}
		return nextEvent(t, s, "permission")
	}
	a := request("1", "allow_always", "private-yes", object{"kind": "execute", "title": "private title", "rawInput": object{"command": "TOKEN=private git status"}})
	b := request("2", "reject_once", "private-no", object{"kind": "read", "toolCallId": "b", "rawInput": object{"filePath": "/docs/guide.md"}})
	if err := s.Respond(a.PermissionID, "deny"); err != ErrInvalid || wire.Len() != 0 {
		t.Fatalf("unoffered choice sent: %v %s", err, wire)
	}
	for _, event := range []Event{a, b} {
		raw, err := json.Marshal(event)
		if err != nil || strings.Contains(string(raw), "private") {
			t.Fatal(string(raw), err)
		}
	}
	if !slices.Equal(a.Options, []PermissionOption{{"allow_always", "Always allow", "allow", "always"}}) || !slices.Equal(b.Options, []PermissionOption{{"deny", "Deny once", "deny", "once"}}) {
		t.Fatal(a.Options, b.Options)
	}
	if len(s.Snapshot().Permissions) != 2 || a.Detail != "$ git status" || b.Detail != "/docs/guide.md" || b.ItemID != "b" {
		t.Fatal(a, b)
	}
	if err := s.Respond(a.PermissionID, "allow_always"); err != nil {
		t.Fatal(err)
	}
	if err := s.Respond(a.PermissionID, "allow_always"); err != ErrInvalid {
		t.Fatal("stale response", err)
	}
	pending := s.Snapshot().Permissions
	if len(pending) != 1 || pending[0].PermissionID != b.PermissionID {
		t.Fatal(pending)
	}
	if err := s.Respond(b.PermissionID, "deny"); err != nil || len(s.Snapshot().Permissions) != 0 {
		t.Fatal(err)
	}
	if got := wire.String(); strings.Count(got, "\n") != 2 || !strings.Contains(got, `"optionId":"private-yes"`) || !strings.Contains(got, `"optionId":"private-no"`) {
		t.Fatal(got)
	}
}

func TestCodexPermissionOptions(t *testing.T) {
	s, wire := approvalSession()
	s.codex = true
	params := object{
		"threadId": "native", "turnId": "turn", "command": "git status --token private",
		"availableDecisions": []any{"acceptForSession", "decline", "cancel", object{"secret": "private"}},
	}
	if !s.dispatch(frame{ID: json.RawMessage("3"), Method: "item/commandExecution/requestApproval", Params: params}) {
		t.Fatal("request rejected")
	}
	e := nextEvent(t, s, "permission")
	want := []PermissionOption{{"allow_session", "Allow for this session", "allow", "session"}, {"cancel", "Cancel turn", "cancel", "turn"}, {"deny", "Deny once", "deny", "once"}}
	if e.Category != "execute" || e.Detail != "$ git status …" || !slices.Equal(e.Options, want) || s.Respond(e.PermissionID, "allow") != ErrInvalid {
		t.Fatal(e)
	}
	e.Options[0].ID = "bad"
	s.Snapshot().Permissions[0].Options[0].Label = "bad"
	if !slices.Equal(s.Snapshot().Permissions[0].Options, want) {
		t.Fatal("shared options")
	}
	if err := s.Respond(e.PermissionID, "allow_session"); err != nil || !strings.Contains(wire.String(), `"decision":"acceptForSession"`) {
		t.Fatal(err, wire)
	}
	delete(params, "availableDecisions")
	params["grantRoot"] = "/tmp/sk-veryprivatekey123"
	if !s.dispatch(frame{ID: json.RawMessage("4"), Method: "item/fileChange/requestApproval", Params: params}) {
		t.Fatal("file request rejected")
	}
	e = nextEvent(t, s, "permission")
	if e.Category != "edit" || e.Detail != "" || !slices.Equal(e.Choices, []string{"allow", "deny"}) {
		t.Fatal(e)
	}
}

func TestClaudePermissionOptions(t *testing.T) {
	s, wire := approvalSession()
	s.claude = &claudeState{}
	s.caps.Permissions = Supported
	input := object{"file_path": "/docs/guide.md", "token": "private"}
	if !s.claudeAsk(object{"request_id": "ask", "request": object{"subtype": "can_use_tool", "tool_name": "Read", "input": input}}) {
		t.Fatal("request rejected")
	}
	e := nextEvent(t, s, "permission")
	want := []PermissionOption{{"allow", "Allow once", "allow", "once"}, {"deny", "Deny once", "deny", "once"}}
	if e.Category != "read" || e.Detail != "/docs/guide.md" || !slices.Equal(e.Options, want) || s.Respond(e.PermissionID, "allow_session") != ErrInvalid {
		t.Fatal(e)
	}
	if err := s.Respond(e.PermissionID, "allow"); err != nil || !strings.Contains(wire.String(), `"token":"private"`) {
		t.Fatal("native input changed")
	}
}

func TestPermissionBoundaries(t *testing.T) {
	s, wire := approvalSession()
	params := object{"sessionId": "native", "options": []any{object{"kind": "allow_always", "optionId": "yes"}}}
	f := frame{ID: json.RawMessage("1"), Method: "session/request_permission", Params: params}
	s.dispatch(f)
	e := nextEvent(t, s, "permission")
	if len(e.Choices) != 0 || s.Respond(e.PermissionID, "allow") != ErrInvalid {
		t.Fatal("persistent grant visible as a legacy choice", e)
	}
	s.finish("done", "cancelled")
	if s.Respond(e.PermissionID, "allow_always") != ErrInvalid || wire.Len() != 0 {
		t.Fatal("answered cancelled request")
	}
	s.turn, s.iteration = "next", true
	s.dispatch(f)
	if len(s.Snapshot().Permissions) != 0 || !strings.Contains(wire.String(), `"outcome":"cancelled"`) {
		t.Fatal("iteration did not cancel an allow-only request")
	}
	s.iteration, s.codex = false, true
	f = frame{ID: json.RawMessage("2"), Method: "item/commandExecution/requestApproval", Params: object{
		"threadId": "native", "turnId": "next", "availableDecisions": []any{"unknown"},
	}}
	s.dispatch(f)
	if len(s.Snapshot().Permissions) != 0 || !strings.Contains(wire.String(), `"error"`) {
		t.Fatal("invented a response to an unknown decision")
	}
}

func TestCodexCancelRetiresPendingPermissions(t *testing.T) {
	s, wire := approvalSession()
	s.codex = true
	for _, id := range []string{"1", "2"} {
		s.dispatch(frame{ID: json.RawMessage(id), Method: "item/commandExecution/requestApproval", Params: object{
			"threadId": "native", "turnId": "turn", "availableDecisions": []any{"cancel", "acceptForSession"},
		}})
	}
	first, second := nextEvent(t, s, "permission"), nextEvent(t, s, "permission")
	if err := s.Respond(first.PermissionID, "cancel"); err != nil || !strings.Contains(wire.String(), `"decision":"cancel"`) {
		t.Fatal(err, wire)
	}
	size := wire.Len()
	if err := s.Respond(second.PermissionID, "allow_session"); err != ErrInvalid || wire.Len() != size {
		t.Fatal("sent approval during cancellation", err, wire)
	}
	if !s.cancelling || len(s.Snapshot().Permissions) != 0 {
		t.Fatal("turn cancellation left pending requests")
	}
}

func TestApprovalAdmissionBudget(t *testing.T) {
	s, wire := approvalSession()
	s.codex, s.iteration = true, true
	request := func(id int, item string) {
		t.Helper()
		f := frame{ID: json.RawMessage(strconv.Itoa(id)), Method: "item/commandExecution/requestApproval", Params: object{
			"threadId": "native", "turnId": "turn", "itemId": item,
		}}
		if !s.dispatch(f) {
			t.Fatal("connection closed")
		}
	}
	request(1, strings.Repeat("x", 1<<20))
	request(2, strings.Repeat("<", 2048))
	if len(s.Snapshot().Permissions) != 0 || strings.Count(wire.String(), `"error"`) != 2 {
		t.Error("oversized request admitted")
	}
	for i := range 65 {
		request(3+i, "bounded")
	}
	if len(s.Snapshot().Permissions) != 64 || strings.Count(wire.String(), `"error"`) != 3 || strings.Contains(wire.String(), "accept") {
		t.Fatal("excess requests must fail closed")
	}
}

func TestClaudeApprovalEncodingLimit(t *testing.T) {
	s, wire := approvalSession()
	s.claude = &claudeState{}
	s.caps.Permissions = Supported
	// The inbound frame fits, but every '<' in updatedInput expands to six bytes.
	line := []byte(`{"type":"control_request","request_id":"ask","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"content":"` + strings.Repeat("<", maxFrame/6) + `"}}}`)
	if !s.claudeFrame(line) {
		t.Fatal("valid request rejected")
	}
	e := nextEvent(t, s, "permission")
	if err := s.Respond(e.PermissionID, "allow"); err != ErrInvalid || wire.Len() != 0 {
		t.Fatal("unexpected write", err)
	}
	if pending := s.Snapshot().Permissions; len(pending) != 1 || pending[0].PermissionID != e.PermissionID {
		t.Fatal("pre-write rejection lost pending request")
	}
	if err := s.Respond(e.PermissionID, "deny"); err != nil || !strings.Contains(wire.String(), `"behavior":"deny"`) || len(s.Snapshot().Permissions) != 0 {
		t.Fatal("unable to deny", err)
	}
}

type shortApprovalWire struct{ approvalWire }

func (w *shortApprovalWire) Write(p []byte) (int, error) {
	w.Buffer.Write(p[:1])
	return 1, io.ErrShortWrite
}

func TestClaudeApprovalPartialWrite(t *testing.T) {
	s, _ := approvalSession()
	wire := &shortApprovalWire{}
	s.once.Do(func() {}) // No child process to stop on this in-memory wire.
	s.stdin, s.claude, s.caps.Permissions = wire, &claudeState{}, Supported
	if !s.claudeAsk(object{"request_id": "ask", "request": object{"subtype": "can_use_tool"}}) {
		t.Fatal("valid request rejected")
	}
	id := nextEvent(t, s, "permission").PermissionID
	if err := s.Respond(id, "allow"); err != ErrClosed || len(s.Snapshot().Permissions) != 0 {
		t.Fatal("uncertain request left pending", err)
	}
	if err := s.Respond(id, "deny"); err != ErrInvalid || wire.Len() != 1 {
		t.Fatal("second write after uncertain delivery", err)
	}
}

func TestClaudeOversizedApprovalMetadata(t *testing.T) {
	s, wire := approvalSession()
	s.claude, s.caps.Permissions = &claudeState{}, Supported
	if !s.claudeAsk(object{"request_id": "ask", "request": object{"subtype": "can_use_tool", "tool_use_id": strings.Repeat("x", 8192)}}) ||
		len(s.Snapshot().Permissions) != 0 || !strings.Contains(wire.String(), `"behavior":"deny"`) {
		t.Fatal("oversized request not denied")
	}
}
