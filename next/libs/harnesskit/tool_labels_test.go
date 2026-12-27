package harnesskit

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"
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
		e := codexItem(object{"type": "commandExecution", "command": command, "exitCode": json.Number("1"), "aggregatedOutput": "secret"})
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

func TestFullMCPCall(t *testing.T) {
	input := object{"text": "привет", "items": []any{object{"n": 42, "apiKey": "private"}, false, nil}}
	const args = `({"items":[{"apiKey":"private","n":42},false,null],"text":"привет"})`
	c := codexItem(object{"type": "mcpToolCall", "server": "tb_example", "tool": "echo", "arguments": input, "result": "private"})
	if c.Detail != "tb_example.echo" || c.Call != c.Detail+args || c.Command != "" {
		t.Errorf("Codex %+v", c)
	}
	claude := claudeEvents(object{"type": "assistant", "message": object{"content": []any{
		object{"type": "tool_use", "name": "mcp__tb_example__echo", "input": input},
	}}})
	if claude[0].Call != "mcp__tb_example__echo"+args {
		t.Errorf("Claude %+v", claude)
	}
	s := Session{loading: true}
	s.acpUpdate(object{"sessionUpdate": "tool_call_update", "status": "completed",
		"rawOutput": object{"metadata": object{"toolCalls": []any{
			object{"tool": "tb_example.echo", "input": input, "output": "private"},
			object{"tool": "tb_example.ping", "input": object{}},
		}}}})
	if s.replay[0].Call != "tb_example.echo"+args+"\ntb_example.ping({})" {
		t.Errorf("OpenCode %+v", s.replay)
	}
}

func TestMCPCallCredentials(t *testing.T) {
	args := object{
		"headers":      object{"Authorization": "Bearer private", "X-API-Key": "private"},
		"access_token": "private", "password": "private", "url": "https://name:private@example.com?token=private",
		"command": "curl --token private", "query": "id=123",
	}
	e := codexItem(object{"type": "mcpToolCall", "tool": "fetch", "arguments": args})
	want, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	if e.Call != "fetch("+string(want)+")" {
		t.Fatal(e.Call)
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
		"/bin/bash -lc 'export HOME=/tmp/test\nconst browser=await chromium.launch();\nconst url=\"http://localhost/?theme=dark&id=logs\"'",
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
		if e.Command != command+"; pwd" {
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

func TestCodexCommandOutput(t *testing.T) {
	out := "first\n" + strings.Repeat("middle\n", 23) + "last\n"
	item := object{"type": "commandExecution", "status": "completed", "aggregatedOutput": out, "durationMs": json.Number("0")}
	e := codexItem(item)
	if e.DurationMS == nil || *e.DurationMS != 0 || !strings.HasPrefix(e.OutputPreview, "first\n") || !strings.HasSuffix(e.OutputPreview, "last") || !strings.Contains(e.OutputPreview, "…") || strings.Count(e.OutputPreview, "\n") > 8 {
		t.Fatal(e)
	}
	for _, data := range []string{
		"API_TOKEN=private value", "Authorization: Bearer private", "https://a:private@host/",
		"{\"access_token\": \"private\"}", "-----BEGIN OPENSSH PRIVATE KEY-----\nprivate\n-----END OPENSSH PRIVATE KEY-----", "PATH=/bin\nFOO=private",
	} {
		item["aggregatedOutput"] = data
		if got := codexItem(item).OutputPreview; got != data {
			t.Errorf("preview %q, want %q", got, data)
		}
	}
	item["aggregatedOutput"] = "first" + strings.Repeat("界", 3000) + "last"
	if got := codexItem(item).OutputPreview; len(got) > 2048 || !strings.HasPrefix(got, "first") || !strings.HasSuffix(got, "last") || strings.Contains(got, "�") {
		t.Errorf("bad preview length %d", len(got))
	}
	item["type"] = "mcpToolCall"
	if got := codexItem(item); got.OutputPreview != "" || got.DurationMS == nil || *got.DurationMS != 0 {
		t.Fatal("MCP should keep duration only")
	}
}

func TestLiveToolDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := Session{turn: "one", events: make(chan Event, 1)}
		emit := func(e Event) *int64 {
			s.emit(e)
			return (<-s.events).DurationMS
		}
		a := Event{Kind: "tool", ItemID: "a"}
		b := Event{Kind: "tool", ItemID: "b"}
		emit(a)
		time.Sleep(time.Second)
		emit(b)
		emit(a)
		time.Sleep(25 * time.Millisecond)
		if d := emit(Event{Kind: "result", ItemID: "a", Status: "failed"}); d == nil || *d != 1025 {
			t.Fatalf("lost original start: %v", d)
		}
		if d := emit(Event{Kind: "result", ItemID: "b", DurationMS: new(int64)}); d == nil || *d != 0 {
			t.Fatal("overrode reported time")
		}
		emit(a)
		s.finish("done", "cancelled")
		<-s.events
		s.turn = "two"
		if emit(Event{Kind: "result", ItemID: "a"}) != nil {
			t.Fatal("leaked start across turns")
		}
		s.loading = true
		s.emit(a)
		s.emit(Event{Kind: "result", ItemID: "a"})
		if s.replay[1].DurationMS != nil {
			t.Fatal("timed history replay")
		}
	})
}
