package harnesskit

import "testing"

func TestToolLabels(t *testing.T) {
	c := codexItem(object{"type": "commandExecution", "id": "a", "command": "secret"})
	if c.Text != "commandExecution" {
		t.Errorf("Codex %+v", c)
	}
	s := Session{loading: true}
	s.acpUpdate(object{"sessionUpdate": "tool_call", "kind": "read", "title": "secret"})
	s.acpUpdate(object{"sessionUpdate": "tool_call", "kind": "secret", "rawInput": "secret"})
	if len(s.replay) != 2 || s.replay[0].Text != "read" || s.replay[1].Text != "" {
		t.Errorf("ACP %+v", s.replay)
	}
	events := claudeEvents(object{"type": "assistant", "message": object{"content": []any{
		object{"type": "tool_use", "id": "a", "name": "Bash", "input": "secret"},
		object{"type": "tool_use", "id": "b", "name": "secret"},
		object{"type": "tool_result", "tool_use_id": "a", "is_error": true, "content": "secret"},
	}}})
	if len(events) != 3 || events[0].Text != "Bash" || events[1].Text != "" || events[2].Text != "" || events[2].Status != "failed" {
		t.Errorf("Claude %+v", events)
	}
}
