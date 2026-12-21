package harnesskit

import (
	"strings"
	"testing"
)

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

func TestToolDetails(t *testing.T) {
	for command, want := range map[string]string{
		"PROMPT='/bin/cat /private/value now' pwd":               "",
		"PROMPT='please cat /private/value now' pwd":             "",
		"PROMPT=please\\ cat /private/value pwd":                 "",
		"/bin/bash -lc 'pwd; ls -la'":                            "$ pwd ; ls -la",
		"go test ./internal/cli/...":                             "$ go test ./internal/cli/...",
		"cat README.md":                                          "$ cat README.md",
		"cat --password secret.txt":                              "$ cat …",
		"cat auth.secret.token":                                  "$ cat …",
		"/bin/bash -lc 'pwd && ls -la'":                          "$ pwd && ls -la",
		"/usr/bin/zsh -lc 'git status --short'":                  "$ git status --short",
		"go test ./...":                                          "$ go test ./...",
		"tmail reply --body secret":                              "$ tmail reply …",
		"curl -H 'Authorization: secret' https://secret.invalid": "$ curl …",
		"echo secret":                                            "$ echo …",
		"git status --token=secret":                              "$ git status …",
		"SECRET=secret pwd":                                      "$ pwd",
		"secret":                                                 "",
	} {
		e := codexItem(object{"type": "commandExecution", "command": command, "exitCode": float64(1), "aggregatedOutput": "secret"})
		if e.Detail != want || e.ExitCode == nil || *e.ExitCode != 1 {
			t.Errorf("%q got %+v", command, e)
		}
	}
	mcp := codexItem(object{"type": "mcpToolCall", "server": "github", "tool": "get_issue", "arguments": object{"token": "secret"}})
	change := codexItem(object{"type": "fileChange", "changes": []any{object{"path": "src/main.go", "diff": "secret"}}})
	if mcp.Detail != "github.get_issue" || change.Detail != "src/main.go" {
		t.Fatal(mcp, change)
	}
	s := Session{loading: true}
	s.acpUpdate(object{"sessionUpdate": "tool_call", "kind": "execute", "rawInput": object{"command": "git diff", "env": "secret"}})
	s.acpUpdate(object{"sessionUpdate": "tool_call", "kind": "read", "locations": []any{object{"path": "docs/guide.md"}}})
	if s.replay[0].Detail != "$ git diff" || s.replay[1].Detail != "docs/guide.md" {
		t.Fatal(s.replay)
	}
	events := claudeEvents(object{"type": "assistant", "message": object{"content": []any{
		object{"type": "tool_use", "name": "Bash", "input": object{"command": "pwd"}},
		object{"type": "tool_use", "name": "Read", "input": object{"file_path": "/tmp/main.go"}},
	}}})
	if events[0].Detail != "$ pwd" || events[1].Detail != "/tmp/main.go" {
		t.Fatal(events)
	}
}

func TestFullToolCommand(t *testing.T) {
	const command = "/bin/bash -lc 'git status --short; ./scripts/check --format=wide a b c d e f g h i j k l m n\nprintf \"готово\"'"
	input := object{"command": command, "env": object{"token": "private"}}
	c := codexItem(object{"type": "commandExecution", "command": command, "aggregatedOutput": "private"})
	s := Session{loading: true}
	s.acpUpdate(object{"sessionUpdate": "tool_call", "kind": "execute", "rawInput": input})
	claude := claudeEvents(object{"type": "assistant", "message": object{"content": []any{object{"type": "tool_use", "name": "Bash", "input": input}}}})
	for _, e := range []Event{c, s.replay[0], claude[0]} {
		if e.Command != command || e.Detail == command {
			t.Fatalf("command or preview lost: %+v", e)
		}
	}
}

func TestCommandCredentials(t *testing.T) {
	for _, command := range []string{
		"PROMPT='some private data' git show",
		"SECRET=private make check",
		"tool --token private --api-key='private value'",
		"curl -H 'Authorization: Bearer private' https://example.com",
		"curl https://name:private@example.com?token=private",
		"tmail reply --body 'private message'",
		"curl -u alice:private https://example.com",
		"curl -H 'Authorization: Bearer private' --cookie 'secret=private' http://example.com",
		"curl -H 'Authorization: token private' http://example.com",
	} {
		e := codexItem(object{"type": "commandExecution", "command": command + "; pwd"})
		if strings.Contains(e.Command, "private") || !strings.HasSuffix(e.Command, "; pwd") {
			t.Errorf("unexpected command %q", e.Command)
		}
	}
}

func TestKeepCommandOptions(t *testing.T) {
	const command = "git status -u --short; python -u ./run.py --format=json"
	var e Event
	e.setCommand(command)
	if e.Command != command {
		t.Fatal(e.Command)
	}
}
