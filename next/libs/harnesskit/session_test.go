package harnesskit

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func fake(t *testing.T, name string) Config {
	t.Helper()
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexec \"$TEST_EXE\" -test.run=^TestChild$ -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return Config{Harness: name, CWD: dir, Env: []string{"HOME=" + dir, "PATH=" + dir, "TEST_EXE=" + exe, "FAKE=" + name}}
}

func nextEvent(t *testing.T, s *Session, kind string) Event {
	t.Helper()
	select {
	case e, ok := <-s.Events():
		if !ok || e.Kind != kind || e.SessionID != s.ID() || e.RequestID == "" {
			t.Fatalf("want %s, got %+v", kind, e)
		}
		return e
	case <-time.After(4 * time.Second):
		t.Fatalf("timeout waiting for %s", kind)
	}
	return Event{}
}

func TestInputCorrelation(t *testing.T) {
	for _, name := range []string{"codex", "opencode", "claude"} {
		t.Run(name, func(t *testing.T) {
			c := fake(t, name)
			c.Env = append(c.Env, "CORRELATE=1")
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.SendRequest("reject", "a"); err != nil {
				t.Fatal(err)
			}
			first := nextEvent(t, s, "user")
			if first.ClientRequestID != "a" || first.Text != "reject" || first.RequestID == "a" {
				t.Fatal(first)
			}
			if name == "claude" {
				// Local delivery must not turn a late refusal into model progress.
				if e := nextEvent(t, s, "error"); e.Status != "rejected" || e.ClientRequestID != "" {
					t.Fatal(e)
				}
				return
			}
			nextEvent(t, s, "delta")
			p := nextEvent(t, s, "permission")
			if err := s.SendRequest("reject", "busy"); err != ErrBusy {
				t.Fatal(err)
			}
			if err := s.Respond(p.PermissionID, "deny"); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "delta")
			if err := s.SteerRequest("reject", "b", "stale"); err != ErrBusy {
				t.Fatal(err)
			}
			if err := s.SteerRequest("reject", "b", ""); err != ErrInvalid {
				t.Fatal(err)
			}
			if err := s.SteerRequest("reject", "b", first.RequestID); err != nil {
				t.Fatal(err)
			}
			if name == "codex" {
				// This fixture completes the turn before acknowledging steering.
				nextEvent(t, s, "done")
				if first.RequestID != "turn" || first.ItemID != "native-item" {
					t.Fatal(first)
				}
			}
			second := nextEvent(t, s, "user")
			if second.RequestID != first.RequestID || second.ClientRequestID != "b" || second.Text != first.Text || second.Seq <= first.Seq {
				t.Fatal(first, second)
			}
			if name == "opencode" {
				if err := s.Send("legacy"); err != nil {
					t.Fatal(err)
				}
				if e := nextEvent(t, s, "user"); e.ItemID != "steer-legacy" || e.ClientRequestID != "" {
					t.Fatal(e)
				}
				if err := s.SendRequest("declined", "c"); err != ErrRejected {
					t.Fatal(err)
				}
				if e := nextEvent(t, s, "user"); e.ItemID != "late-echo" || e.ClientRequestID != "" {
					t.Fatal(e)
				}
				if err := s.Cancel(); err != nil {
					t.Fatal(err)
				}
				nextEvent(t, s, "done")
			}
			if err := s.SteerRequest("late", "c", first.RequestID); err != ErrBusy {
				t.Fatal(err)
			}
		})
	}
}

func TestACPEchoInterleaving(t *testing.T) {
	for _, tc := range []struct {
		name            string
		firstCorrelated bool
		want            []string
	}{
		{"correlated then legacy", true, []string{"second", "second", ""}},
		{"legacy then correlated", false, []string{"first", "", "first"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Session{id: "native", turn: "turn", events: make(chan Event, 8)}
			chunk := func(id string) {
				s.acpUpdate(object{"sessionUpdate": "user_message_chunk", "messageId": id, "content": object{"type": "text", "text": "same"}})
			}
			s.suppressACPEcho = tc.firstCorrelated
			chunk("first")
			chunk("")
			s.suppressACPEcho = !tc.firstCorrelated
			chunk("second")
			chunk("first")
			chunk("second")
			chunk("")
			s.finish("done", "end_turn")

			for _, id := range tc.want {
				if e := nextEvent(t, s, "user"); e.ItemID != id {
					t.Fatalf("want chunk from %q, got %+v", id, e)
				}
			}
			nextEvent(t, s, "done")
			// A later turn can reuse an ID with a different suppression decision.
			s.turn = "next"
			chunk("first")
			s.finish("done", "end_turn")
			if tc.firstCorrelated {
				nextEvent(t, s, "user")
			}
			nextEvent(t, s, "done")
		})
	}
}

func TestSessionContract(t *testing.T) {
	for _, name := range []string{"codex", "opencode"} {
		t.Run(name, func(t *testing.T) {
			c := fake(t, name)
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.ID() != "native" {
				t.Fatal(s.ID())
			}
			sent := make(chan error, 1)
			go func() { sent <- s.Send("first") }()
			select {
			case err = <-sent:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Send waited for completion")
			}
			e := nextEvent(t, s, "delta")
			if e.Text != "public" || e.Seq != 1 {
				t.Fatal(e)
			}
			p := nextEvent(t, s, "permission")
			if p.RequestID != e.RequestID || p.Seq != 2 || p.PermissionID == "" {
				t.Fatal(p)
			}
			if !errors.Is(s.Send("busy"), ErrBusy) {
				t.Fatal("pending permission")
			}
			if err = s.Respond(p.PermissionID, "deny"); err != nil {
				t.Fatal(err)
			}
			if s.Respond(p.PermissionID, "deny") == nil {
				t.Fatal("duplicate response")
			}
			if nextEvent(t, s, "delta").Text != "denied" {
				t.Fatal("expected denial")
			}
			if err = s.Steer("stale", "steer"); err != ErrBusy {
				t.Fatal(err)
			}
			if err = s.Send("steer"); err == nil {
				t.Fatal("unexpected second turn")
			}
			if name != "codex" {
				if !errors.Is(err, ErrBusy) {
					t.Fatal(err)
				}
				if err = s.Cancel(); err != nil {
					t.Fatal(err)
				}
			}
			if end := nextEvent(t, s, "done"); end.RequestID != p.RequestID {
				t.Fatal(end)
			}
			if err = s.Steer(p.RequestID, "late"); err != ErrBusy {
				t.Fatal(err)
			}
			if name == "codex" && s.Snapshot().TurnID != "turn" {
				t.Fatal(s.Snapshot())
			}
			hist, err := s.History(context.Background())
			if err != nil || len(hist) != 1 || hist[0].Text != "history" {
				t.Fatalf("%v %v", hist, err)
			}
			if err = s.Close(); err != nil {
				t.Fatal(err)
			}
			c.SessionID = "native"
			s, err = Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err = s.Send("first"); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "delta")
			nextEvent(t, s, "permission")
			if err = s.Cancel(); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "done")
		})
	}
}

func TestChild(t *testing.T) {
	name := os.Getenv("FAKE")
	if name != "" && os.Args[len(os.Args)-1] == "--help" {
		os.Stdout.WriteString("--config --standalone --setting-sources\n")
		os.Exit(0)
	}
	if name == "opencode" && os.Args[len(os.Args)-1] == "--standalone" {
		os.Stdout.WriteString("example/two\nother/one\n")
		os.Exit(0)
	}
	if name == "" {
		return
	}
	defer os.Exit(0)
	if name == "claude" {
		claudeChild()
		return
	}
	d := json.NewDecoder(os.Stdin)
	w := json.NewEncoder(os.Stdout)
	type obj = map[string]any
	var prompt any
	titleReads := 0
	settings := os.Getenv("TEST_SETTINGS") == "1"
	steer := os.Getenv("STEER") == "1"
	model := "test"
	if settings {
		if strings.Contains(strings.Join(os.Environ(), " "), "=private") {
			return
		}
		if name == "opencode" {
			model = "tariboy/test"
			if !strings.Contains(os.Getenv("OPENCODE_CONFIG_CONTENT"), "http://127.0.0.1:4567/lease/v1") {
				return
			}
		}
	}
	options := []any{obj{"id": "model", "currentValue": model}, obj{"id": "effort", "currentValue": "medium", "options": []any{obj{"value": "low"}}}, obj{"id": "mode", "currentValue": "plan"}}
	emit := func(method string, p obj, id any) {
		m := obj{"method": method, "params": p, "jsonrpc": "2.0"}
		if id != nil {
			m["id"] = id
		}
		w.Encode(m)
	}
	update := func(text string) {
		if name == "codex" {
			emit("item/agentMessage/delta", obj{"threadId": "native", "turnId": "turn", "delta": text}, nil)
		} else {
			emit("session/update", obj{"sessionId": "native", "update": obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": text}}}, nil)
		}
	}
	for {
		var m obj
		if d.Decode(&m) != nil {
			return
		}
		id := m["id"]
		params, _ := m["params"].(obj)
		reply := func(r obj) { w.Encode(obj{"jsonrpc": "2.0", "id": id, "result": r}) }
		if (m["method"] == "thread/resume" || m["method"] == "session/load") && os.Getenv("LOSS") != "" {
			issue := obj{"code": -32603, "message": "secret"}
			if os.Getenv("LOSS") == "yes" {
				switch name {
				case "codex":
					issue = obj{"code": -32600, "message": "no rollout found for thread id native"}
				case "opencode":
					issue = obj{"code": -32602, "message": "Invalid params: session not found: native", "data": obj{"sessionId": "native"}}
				}
			}
			w.Encode(obj{"id": id, "error": issue})
			continue
		}
		if method := os.Getenv("CAPTURE_MCP"); method != "" && m["method"] == method {
			servers := params["mcpServers"]
			if name == "codex" {
				servers = child(params, "config")["mcp_servers"]
			}
			data, _ := json.Marshal(servers)
			if err := os.WriteFile("mcp", data, 0600); err != nil {
				return
			}
		}
		switch m["method"] {
		case "initialize":
			version := "2.5.1"
			agent := "codex/0.178.0"
			if os.Getenv("UNKNOWN_VERSION") != "" {
				agent = "codex/0.1.0"
				version = ""
			}
			caps := obj{"loadSession": true}
			if os.Getenv("CAPTURE_MCP") == "session/resume" {
				caps["sessionCapabilities"] = obj{"resume": obj{}}
			}
			if os.Getenv("TITLES") != "" {
				caps["sessionCapabilities"] = obj{"list": obj{}}
			}
			reply(obj{"protocolVersion": 1, "agentInfo": obj{"version": version}, "_meta": obj{"steering": obj{"supported": settings || steer || os.Getenv("CORRELATE") != ""}}, "agentCapabilities": caps, "userAgent": agent})
		case "thread/read":
			if params["threadId"] != "native" || params["includeTurns"] != false {
				return
			}
			switch os.Getenv("TITLES") {
			case "timeout":
				continue
			case "rename":
				emit("thread/name/updated", obj{"threadId": "native", "threadName": "Newer"}, nil)
			case "clear":
				reply(obj{"thread": obj{"id": "native", "name": nil, "preview": "private"}})
				continue
			}
			reply(obj{"thread": obj{"id": "native", "name": "Test project", "preview": "private"}})
		case "session/list":
			if os.Getenv("TITLES") == "" {
				return
			}
			if params["cursor"] == nil {
				reply(obj{"sessions": []any{obj{"sessionId": "other", "title": "Wrong"}}, "nextCursor": "more"})
				continue
			}
			titleReads++
			if os.Getenv("TITLES") == "delayed" && titleReads == 1 {
				reply(obj{"sessions": []any{obj{"sessionId": "native", "title": "New session - 2026-12-27T04:19:58.098Z"}}})
				continue
			}
			reply(obj{"sessions": []any{obj{"sessionId": "native", "title": "Test project"}}})
		case "initialized":
		case "thread/start", "thread/resume", "thread/fork":
			if os.Getenv("TITLES") != "" && os.Getenv("READ_ONLY") == "" {
				var title any
				if m["method"] == "thread/resume" {
					title = "Previous"
				}
				reply(obj{"thread": obj{"id": "native", "name": title}})
				continue
			}
			if method := os.Getenv("NATIVE_PROXY"); method != "" {
				provider := child(child(child(params, "config"), "model_providers"), "tariboy")
				if method != m["method"] || params["modelProvider"] != "tariboy" || provider["requires_openai_auth"] != true || provider["supports_websockets"] != true || provider["env_key"] != nil || provider["wire_api"] != "responses" {
					return
				}
			}
			if result, ok := os.LookupEnv("FORK_RESULT"); ok {
				f, err := os.OpenFile("calls", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					return
				}
				f.WriteString(str(m, "method") + " " + str(params, "threadId") + "\n")
				f.Close()
				if result == "refused" {
					w.Encode(obj{"id": id, "error": obj{"code": -32601}})
				} else {
					reply(obj{"thread": obj{"id": result}})
				}
				continue
			}
			if os.Getenv("WRONG_CWD") != "" {
				reply(obj{"thread": obj{"id": "native"}, "cwd": "/unexpected"})
				continue
			}
			if os.Getenv("CUSTOM") != "" {
				reply(obj{"thread": obj{"id": "native"}, "model": params["model"]})
				continue
			}
			if os.Getenv("READ_ONLY") != "" {
				return
			}
			if settings {
				if params["sandbox"] != "workspace-write" || params["approvalsReviewer"] != "auto_review" || str(child(child(child(params, "config"), "model_providers"), "tariboy"), "base_url") != "http://127.0.0.1:4567/lease/v1" {
					return
				}
				reply(obj{"thread": obj{"id": "native"}, "modelProvider": "tariboy", "model": "test", "approvalPolicy": "on-request", "sandbox": obj{"type": "workspaceWrite"}, "approvalsReviewer": "auto_review"})
			} else if params["approvalPolicy"] == "on-request" && params["approvalsReviewer"] == "user" && params["sandbox"] == "workspace-write" {
				reply(obj{"thread": obj{"id": "native"}, "approvalPolicy": "on-request", "sandbox": obj{"type": "workspaceWrite"}, "approvalsReviewer": "user"})
			} else {
				reply(obj{"thread": obj{"id": "native"}})
			}
		case "model/list":
			if params["includeHidden"] == true {
				return
			}
			if params["cursor"] == nil {
				reply(obj{"nextCursor": "more", "data": []any{obj{"model": "other"}}})
				continue
			}
			if os.Getenv("FAIL_PAGE") != "" {
				w.Encode(obj{"id": id, "error": obj{"code": -32602}})
				continue
			}
			reply(obj{"data": []any{obj{"model": "test", "supportedReasoningEfforts": []any{obj{"reasoningEffort": "low"}}}}})
		case "session/load", "session/new", "session/resume":
			if m["method"] == "session/load" {
				update("history")
			}
			reply(obj{"sessionId": "native", "configOptions": options})
		case "session/set_config_option":
			if os.Getenv("CUSTOM") != "" {
				for _, o := range options {
					if o.(obj)["id"] == params["configId"] {
						o.(obj)["currentValue"] = params["value"]
					}
				}
				reply(obj{"configOptions": options})
				continue
			}
			if params["configId"] != "effort" || params["value"] != "low" {
				return
			}
			options[1].(obj)["currentValue"] = "low"
			reply(obj{"configOptions": options})
		case "_session/steering":
			if str(child(child(params, "_meta"), "steering"), "idleBehavior") != "promptRequired" {
				return
			}
			if os.Getenv("CORRELATE") != "" {
				text := str(list(params, "prompt")[0], "text")
				echo := func(item string) {
					emit("session/update", obj{"sessionId": "native", "update": obj{"sessionUpdate": "user_message_chunk", "messageId": item, "content": obj{"type": "text", "text": "echo"}}}, nil)
				}
				if text == "declined" {
					reply(obj{"outcome": "promptRequired"})
					echo("late-echo")
				} else {
					echo("steer-" + text)
					reply(obj{"outcome": "injected"})
				}
				continue
			}
			if steer {
				reply(obj{"outcome": "injected"})
				emit("session/update", obj{"sessionId": "native", "update": obj{"sessionUpdate": "user_message_chunk", "content": list(params, "prompt")[0]}}, nil)
				update("after steering")
			} else {
				reply(obj{"outcome": "promptRequired"})
			}
			w.Encode(obj{"id": prompt, "result": obj{"stopReason": "end_turn"}})
		case "thread/items/list":
			if os.Getenv("LEGACY_LIST") != "" {
				items := make([]obj, 51)
				for i := range items {
					items[i] = obj{"turnId": "turn", "item": obj{"type": "agentMessage", "text": "old"}}
				}
				reply(obj{"data": items})
				continue
			}
			reply(obj{"data": []any{obj{"turnId": "turn", "item": obj{"type": "agentMessage", "text": "history"}}}})
		case "thread/turns/list":
			switch os.Getenv("CODEX_TURNS") {
			case "pages":
				if params["sortDirection"] != "desc" || params["itemsView"] != "full" || params["threadId"] != "native" {
					return
				}
				reply(historyTurns(params))
				continue
			case "":
				w.Encode(obj{"id": id, "error": obj{"code": -32601}})
				continue
			case "failed":
				failure := obj{"codexErrorInfo": "modelNotFound", "message": "secret-key"}
				reply(obj{"data": []any{obj{"id": "a", "items": []any{obj{"type": "userMessage", "id": "p"}}, "status": "failed", "error": failure}, obj{"id": "b", "items": []any{obj{"type": "agentMessage", "id": "r", "text": "ok"}}}}})
				continue
			case "denied":
				w.Encode(obj{"id": id, "error": obj{"code": -32603}})
				continue
			}
			if params["threadId"] != "native" || params["sortDirection"] != "asc" || params["itemsView"] != "full" {
				return
			}
			switch params["cursor"] {
			case nil:
				items := []any{obj{"type": "userMessage", "content": []any{obj{"type": "text", "text": "question"}}},
					obj{"type": "commandExecution", "id": "exec", "command": "git status --short; git diff"}}
				reply(obj{"data": []any{obj{"id": "first", "items": items}}, "nextCursor": "more"})
			case "more":
				reply(obj{"data": []any{obj{"id": "second", "items": []any{obj{"type": "agentMessage", "text": "answer"}}}}})
			default:
				return
			}
		case "session/prompt", "turn/start":
			if os.Getenv("CUSTOM") != "" && params["effort"] == "future" {
				w.Encode(obj{"id": id, "error": obj{"code": -32602}})
				continue
			}
			if prompt != nil {
				return
			}
			prompt = id
			switch early := os.Getenv("EARLY"); early {
			case "image", "resource", "thought":
				update := obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": early}}
				if early == "thought" {
					update = obj{"sessionUpdate": "agent_thought_chunk", "content": obj{"type": "text", "text": "secret"}}
				}
				emit("session/update", obj{"sessionId": "native", "update": update}, nil)
				fallthrough
			case "refuse":
				w.Encode(obj{"id": id, "error": obj{"code": -32602, "message": "secret"}})
				continue
			case "malformed":
				reply(obj{})
				continue
			case "internal":
				w.Encode(obj{"id": id, "error": obj{"code": -32603, "message": "secret"}})
				continue
			}
			if os.Getenv("LATE") != "" {
				for range 200 {
					update("delta")
				}
				w.Encode(obj{"id": id, "error": obj{"code": -1, "message": "secret"}})
				return
			}
			if name == "codex" {
				turn := obj{"id": "turn", "status": "inProgress"}
				if os.Getenv("CORRELATE") != "" {
					item := obj{"type": "userMessage", "id": "native-item"}
					turn["items"] = []obj{item}
					emit("item/started", obj{"threadId": "native", "turnId": "turn", "item": item}, nil)
					reply(obj{"turn": turn})
					emit("item/completed", obj{"threadId": "native", "turnId": "turn", "item": item}, nil)
				} else {
					reply(obj{"turn": turn})
				}
				emit("item/reasoning/textDelta", obj{"threadId": "native", "turnId": "turn", "delta": "secret"}, nil)
				update("public")
				emit("item/commandExecution/requestApproval", obj{"threadId": "native", "turnId": "turn", "itemId": "command"}, "ask")
			} else {
				if os.Getenv("CORRELATE") != "" {
					for _, text := range []string{"re", "ject"} {
						emit("session/update", obj{"sessionId": "native", "update": obj{"sessionUpdate": "user_message_chunk", "messageId": "echo", "content": obj{"type": "text", "text": text}}}, nil)
					}
				}
				emit("session/update", obj{"sessionId": "native", "update": obj{"sessionUpdate": "agent_thought_chunk", "content": obj{"type": "text", "text": "secret"}}}, nil)
				update("public")
				emit("session/request_permission", obj{"sessionId": "native", "toolCall": obj{"kind": "execute", "title": "secret"}, "options": []any{obj{"kind": "reject_once", "optionId": "no"}}}, "ask")
			}
			if os.Getenv("FLOOD") != "" {
				for range 200 {
					update("flood")
				}
			}
		case nil:
			b, _ := json.Marshal(m["result"])
			if strings.Contains(string(b), "decline") || strings.Contains(string(b), "\"no\"") {
				update("denied")
			}
		case "turn/steer", "turn/interrupt":
			if m["method"] == "turn/steer" && os.Getenv("NO_STEER") != "" {
				w.Encode(obj{"id": id, "error": obj{"code": -32601}})
				continue
			}
			if m["method"] == "turn/steer" && steer && params["expectedTurnId"] == "turn" && params["threadId"] == "native" {
				if os.Getenv("WRONG_TURN") != "" {
					reply(obj{"turnId": "other"})
					continue
				}
				reply(obj{"turnId": "turn"})
				update("after steering")
				emit("turn/completed", obj{"threadId": "native", "turn": obj{"id": "turn", "status": "completed"}}, nil)
				continue
			}
			emit("turn/completed", obj{"threadId": "native", "turn": obj{"id": "turn", "status": "interrupted"}}, nil)
			if m["method"] == "turn/steer" {
				if os.Getenv("CORRELATE") != "" && params["expectedTurnId"] == "turn" && params["threadId"] == "native" {
					reply(obj{"turnId": "turn"})
					continue
				}
				if params["expectedTurnId"] != "turn" {
					return
				}
				w.Encode(obj{"id": id, "error": obj{"code": -1, "message": "secret"}})
			} else {
				reply(obj{})
			}
		case "session/cancel":
			id = prompt
			reply(obj{"stopReason": "cancelled"})
		default:
			return
		}
	}
}

func TestCatalog(t *testing.T) {
	c := fake(t, "codex")
	caps, err := Inspect(t.Context(), c.Harness)
	if err != nil || !caps.Installed || caps.History != Unknown {
		t.Fatal(caps, err)
	}
	for _, opts := range []object{{"command": "private"}, {"sandbox": true}, {"sandbox": "read-only"}} {
		c.PermissionMode = "full-access"
		c.HarnessOptions = opts
		if _, err := Open(t.Context(), c); err == nil {
			t.Fatal("invalid options accepted")
		}
	}
	c.HarnessOptions = nil
	s, err := Open(t.Context(), c)
	if err == nil {
		s.Close()
		t.Fatal("full-access accepted without server confirmation")
	}
	c.PermissionMode = ""
	c.Env = append(c.Env, "PATH="+t.TempDir())
	s, err = Open(t.Context(), c)
	if err == nil {
		s.Close()
		t.Fatal("fell back to host PATH")
	}
}
func TestProxyAndSettings(t *testing.T) {
	for _, name := range []string{"codex", "opencode"} {
		t.Run(name, func(t *testing.T) {
			c := fake(t, name)
			c.Env = append(c.Env, "UNKNOWN_VERSION=1", "TEST_SETTINGS=1", "ANTHROPIC_AUTH_TOKEN=private", "OPENAI_API_KEY=private")
			c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
			c.Model = "test"
			c.Effort = "low"
			c.PermissionMode = "default"
			if name == "codex" {
				c.PermissionMode = "auto-review"
			}
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			caps := s.Capabilities()
			if caps.Proxy != Supported || caps.Effort != "low" || caps.PermissionMode != c.PermissionMode {
				t.Fatal(caps)
			}
			if name != "codex" {
				if err = s.Send("first"); err != nil {
					t.Fatal(err)
				}
				nextEvent(t, s, "delta")
				p := nextEvent(t, s, "permission")
				if err = s.Respond(p.PermissionID, "deny"); err != nil {
					t.Fatal(err)
				}
				nextEvent(t, s, "delta")
				if err = s.Send("steer"); err != ErrRejected {
					t.Fatal(err)
				}
				nextEvent(t, s, "done")
			}
		})
	}
}

func TestLateFailureAndOverflow(t *testing.T) {
	c := fake(t, "opencode")
	c.Env = append(c.Env, "LATE=1")
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Send("test"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(4 * time.Second):
		t.Fatal("child blocked by full event buffer")
	}
	first := true
	var last Event
	for e := range s.Events() {
		if first && e.Seq <= 1 {
			t.Fatal("missing gap")
		}
		first = false
		if strings.Contains(e.Text+e.Status, "secret") {
			t.Fatal("leaked protocol error")
		}
		last = e
	}
	if last.Kind != "error" || last.Status != "failed" {
		t.Fatal(last)
	}
}

func TestProxyRequiresSelectedModel(t *testing.T) {
	c := fake(t, "opencode")
	c.Model = "test"
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	c.Env = append(c.Env, "UNKNOWN_VERSION=1")
	s, err := Open(t.Context(), c)
	if err == nil {
		s.Close()
		t.Fatal("accepted unconfirmed managed model")
	}
}

func TestPendingSnapshot(t *testing.T) {
	c := fake(t, "opencode")
	c.Env = append(c.Env, "FLOOD=1")
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.Send("test"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for s.Snapshot().Seq < 202 {
		if time.Now().After(deadline) {
			t.Fatal("no burst")
		}
		time.Sleep(time.Millisecond)
	}
	if first := nextEvent(t, s, "delta"); first.Seq <= 2 {
		t.Fatal(first)
	}
	state := s.Snapshot()
	if state.RequestID == "" || len(state.Permissions) != 1 {
		t.Fatal(state)
	}
	p := state.Permissions[0]
	if p.RequestID != state.RequestID || p.Text != "execute" || len(p.Choices) != 1 || p.Choices[0] != "deny" {
		t.Fatal(p)
	}
	p.Choices[0] = "allow"
	if s.Snapshot().Permissions[0].Choices[0] != "deny" {
		t.Fatal("shared choices")
	}
	if err = s.Respond(p.PermissionID, "deny"); err != nil {
		t.Fatal(err)
	}
	if len(s.Snapshot().Permissions) != 0 {
		t.Fatal("stale permission")
	}
}

func TestIterationSteering(t *testing.T) {
	for _, tc := range []struct {
		name, harness, setting string
		wantErr                error
	}{
		{"codex", "codex", "UNKNOWN_VERSION=1", nil},
		{"opencode", "opencode", "UNKNOWN_VERSION=1", nil},
		{"missing method", "codex", "NO_STEER=1", ErrUnsupported},
		{"wrong turn", "codex", "WRONG_TURN=1", ErrClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fake(t, tc.harness)
			c.Iteration = true
			c.Env = append(c.Env, "STEER=1", tc.setting)
			if tc.harness == "codex" {
				c.SessionID = "native"
				c.PermissionMode = "ask"
			}
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			caps := s.Capabilities()
			if caps.Resume != Supported || caps.Steering != Supported || caps.History != Supported || caps.Permissions != Supported {
				t.Fatal(caps)
			}
			if err = s.Send("start"); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "delta")
			p := nextEvent(t, s, "permission")
			if err = s.Respond(p.PermissionID, "deny"); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "delta")
			if err = s.Send("narrow the scope"); err != tc.wantErr {
				t.Fatalf("steer: got %v, want %v", err, tc.wantErr)
			}
			if err != nil {
				if err = s.Cancel(); err != nil {
					t.Fatal(err)
				}
			} else {
				if e := nextEvent(t, s, "user"); e.RequestID != p.RequestID || e.Text != "narrow the scope" {
					t.Fatal(e)
				}
				nextEvent(t, s, "delta")
			}
			if e := nextEvent(t, s, "done"); e.RequestID != p.RequestID {
				t.Fatal(e)
			}
			if err = s.Send("late"); err != ErrBusy {
				t.Fatal(err)
			}
		})
	}
}

func TestPromptOutcome(t *testing.T) {
	for test, want := range map[string]string{"refuse": "rejected", "malformed": "uncertain", "internal": "uncertain", "thought": "failed", "image": "failed", "resource": "failed"} {
		t.Run(test, func(t *testing.T) {
			c := fake(t, "opencode")
			c.Env = append(c.Env, "EARLY="+test)
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err = s.Send("test"); err != nil {
				t.Fatal(err)
			}
			if e := nextEvent(t, s, "error"); e.Status != want {
				t.Fatal(e)
			}
		})
	}
}

func TestSessionLoss(t *testing.T) {
	for _, name := range []string{"codex", "opencode"} {
		for _, loss := range []string{"yes", "no"} {
			c := fake(t, name)
			c.SessionID = "native"
			c.Env = append(c.Env, "LOSS="+loss)
			_, err := Open(t.Context(), c)
			if err == nil || (loss == "yes") != errors.Is(err, ErrSessionLost) {
				t.Fatalf("%s %s %v", name, loss, err)
			}
		}
	}
}

func TestLaunchGuard(t *testing.T) {
	c := fake(t, "opencode")
	c.HarnessOptions = map[string]any{"unknown": true}
	if !errors.Is(c.Validate(t.Context()), ErrUnsupported) {
		t.Fatal("invalid options accepted")
	}
	c.HarnessOptions = nil
	var group int
	refused := errors.New("cannot record process group")
	c.Started = func(pid int) error { group = pid; return refused }
	if _, err := Open(t.Context(), c); !errors.Is(err, refused) || group <= 1 {
		t.Fatalf("pid %d: %v", group, err)
	}
	if err := syscall.Kill(group, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatal("unreaped process", err)
	}
}

func TestStartupLeaseAfterCrash(t *testing.T) {
	if dir := os.Getenv("TEST_LEASE_PARENT"); dir != "" {
		lease, err := os.OpenFile(filepath.Join(dir, "lease"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil || syscall.Flock(int(lease.Fd()), syscall.LOCK_SH) != nil {
			os.Exit(1)
		}
		_, _ = Open(t.Context(), Config{CWD: dir, Harness: "opencode", Env: []string{"PATH=" + dir + ":/usr/bin:/bin"}, StartupLease: lease, Started: func(int) error {
			// Crash before recording the group, leaving the child running.
			os.Exit(77)
			return nil
		}})
		os.Exit(2)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ntouch started\nfor i in 1 2 3 4 5; do test -e lease || break; sleep 0.3; done\n"
	if err := os.WriteFile(filepath.Join(dir, "opencode"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestStartupLeaseAfterCrash$")
	cmd.Env = append(os.Environ(), "TEST_LEASE_PARENT="+dir)
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 77 {
		t.Fatal(err)
	}
	for until := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(dir, "started")); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("child did not start")
		}
	}
	f, err := os.Open(filepath.Join(dir, "lease"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal("unfenced orphan", err)
	}
}

func TestSnapshotOutcome(t *testing.T) {
	s := Session{turn: "one", events: make(chan Event, 2)}
	s.finish("error", "rejected")
	if state := s.Snapshot(); state.Outcome != "rejected" || state.Seq != 1 {
		t.Fatal(state)
	}
	s.turn = "two"
	if state := s.Snapshot(); state.Outcome != "" {
		t.Fatal(state)
	}
	s.finish("done", "end_turn")
	if state := s.Snapshot(); state.Outcome != "end_turn" || state.Seq != 2 {
		t.Fatal(state)
	}
}

func TestReadHistory(t *testing.T) {
	for _, name := range []string{"codex", "opencode"} {
		c := fake(t, name)
		c.SessionID = "native"
		c.Env = append(c.Env, "READ_ONLY=1")
		hist, err := ReadHistory(t.Context(), c)
		if err != nil || len(hist) != 1 || hist[0].Text != "history" {
			t.Fatal(hist, err)
		}
	}
}

func TestCodexTurnHistoryAfterUpgrade(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "READ_ONLY=1", "UNKNOWN_VERSION=1", "CODEX_TURNS=1")
	events, title, err := c.ReadHistoryWithTitle(t.Context())
	if err != nil || len(events) != 3 || title == nil || *title != "Test project" {
		t.Fatal(events, title, err)
	}
	for i, turn := range []string{"first", "first", "second"} {
		if e := events[i]; e.RequestID != turn || e.SessionID != "native" || e.Seq != uint64(i+1) {
			t.Fatal(e)
		}
	}
	if events[0].Text != "question" || events[1].ItemID != "exec" || events[1].Command != "git status --short; git diff" || events[2].Text != "answer" {
		t.Fatal(events)
	}
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	if events, err := ReadHistory(t.Context(), c); err != nil || len(events) != 3 {
		t.Fatal("offline history", err)
	}
}

func TestCodexHistoryFallback(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "READ_ONLY=1", "UNKNOWN_VERSION=1")
	if events, err := ReadHistory(t.Context(), c); err != nil || len(events) != 1 || events[0].Text != "history" {
		t.Fatal(events, err)
	}
	c.Env = append(c.Env, "CODEX_TURNS=denied")
	if _, err := ReadHistory(t.Context(), c); !errors.Is(err, ErrRejected) {
		t.Fatal("expected rejection without fallback", err)
	}
}

func TestCodexIterationErrors(t *testing.T) {
	const model = "gpt-6.2-terra"
	const message = "The 'gpt-6.2-terra' model is not supported when using Codex with a ChatGPT account."
	const code = "model_not_found"
	known := object{"codexErrorInfo": "modelNotFound", "message": message}
	notify := func(thread, turn string, retry bool) object {
		return object{"threadId": thread, "turnId": turn, "willRetry": retry, "error": known}
	}
	for _, tc := range []struct {
		name                          string
		notification, failure         object
		status, wantCode, wantMessage string
	}{
		{"missing", nil, nil, "failed", "", ""},
		{"unknown", nil, object{"message": message}, "failed", "", ""},
		{"unsafe", nil, object{"codexErrorInfo": "modelNotFound", "message": message + "\nhttps://secret"}, "failed", code, ""},
		{"final", notify("a", "b", false), nil, "failed", code, message},
		{"other thread", notify("x", "b", false), nil, "failed", "", ""},
		{"other turn", notify("a", "x", false), nil, "failed", "", ""},
		{"retry", notify("a", "b", true), nil, "failed", "", ""},
		{"retried successfully", notify("a", "b", true), nil, "completed", "", ""},
		{"wrong model", nil, object{"codexErrorInfo": "modelNotFound", "message": strings.Replace(message, model, "gpt-5", 1)}, "failed", code, ""},
		{"success", notify("a", "b", false), nil, "completed", "", ""},
		{"cancel", notify("a", "b", false), known, "interrupted", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Session{id: "a", turn: "b", iteration: true, events: make(chan Event, 1)}
			if err := s.confirmCodex(Config{Model: model}, nil, object{"thread": object{"id": "a"}, "model": model}); err != nil {
				t.Fatal(err)
			}
			if tc.notification != nil {
				s.codexUpdate(frame{Method: "error", Params: tc.notification})
				if st := s.Snapshot(); st.ErrorCode != "" || st.ErrorMessage != "" {
					t.Fatal(st)
				}
			}
			s.codexUpdate(frame{Method: "turn/completed", Params: object{"threadId": "a", "turn": object{"id": "b", "error": tc.failure, "status": tc.status}}})
			if st := s.Snapshot(); st.ErrorCode != tc.wantCode || st.ErrorMessage != tc.wantMessage || st.Outcome != tc.status {
				t.Fatal(st)
			}
		})
	}
}

func TestCodexErrorModel(t *testing.T) {
	for _, model := range []string{"https://example.com", "gpt-6\nsecret", "sk-123", strings.Repeat("x", 1024), "gpt-6.2-terra"} {
		got := CodexErrorModel("The '" + model + "' model is not supported when using Codex with a ChatGPT account.")
		if model == "gpt-6.2-terra" && got != model || model != "gpt-6.2-terra" && got != "" {
			t.Errorf("%q yielded %q", model, got)
		}
	}
}

func TestCodexResumeWrongDirectory(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "WRONG_CWD=1")
	s, err := Open(t.Context(), c)
	if err == nil {
		s.Close()
	}
	if !errors.Is(err, ErrRejected) {
		t.Fatalf("resume in unexpected cwd: %v", err)
	}
}

func TestACPLegacyModeOptions(t *testing.T) {
	c := Config{Harness: "opencode", PermissionMode: "default"}
	caps, _ := c.Catalog()
	s := Session{caps: caps}
	result := object{"modes": object{"currentModeId": "plan", "availableModes": []any{object{"id": "plan"}, object{"id": "build"}}}}
	if err := s.configureACP(t.Context(), c, result); err != nil {
		t.Fatal(err)
	}
	mode := s.caps.Fields["permission_mode"]
	if s.caps.PermissionMode != "default" || mode.Support != Supported || strings.Join(mode.Values, ",") != "default" {
		t.Fatal(s.caps)
	}
	if err := s.configureACP(t.Context(), c, object{}); err != nil {
		t.Fatal(err)
	}
}

func TestIdleOnly(t *testing.T) {
	c := fake(t, "codex")
	c.Env = append(c.Env, "CORRELATE=1")
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SendIdle("reject", "first"); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, s, "user")
	nextEvent(t, s, "delta")
	p := nextEvent(t, s, "permission")
	if err := s.Respond(p.PermissionID, "deny"); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, s, "delta")
	if err := s.SendIdle("reject", "second"); err != ErrBusy {
		t.Fatal(err)
	}
}

func TestCodexThreadFailure(t *testing.T) {
	for code, want := range map[string]string{"modelNotFound": "model", "contextWindowExceeded": "context", "unauthorized": "sign in", "usageLimitExceeded": "limit", "other": "provider"} {
		s := Session{id: "a", turn: "b", codex: true, events: make(chan Event, 1)}
		failure := object{"codexErrorInfo": code, "message": "secret-key"}
		s.codexUpdate(frame{Method: "turn/completed", Params: object{"threadId": "a", "turn": object{"id": "b", "error": failure, "status": "failed"}}})
		event := <-s.events
		if event.Status != "failed" || !strings.Contains(strings.ToLower(event.Text), want) || strings.Contains(event.Text, "secret-key") {
			t.Errorf("%s: %+v", code, event)
		}
	}
}

func TestCodexFailureStaysWithItsTurn(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "READ_ONLY=1", "CODEX_TURNS=failed")
	events, err := ReadHistory(t.Context(), c)
	if err != nil || len(events) != 3 || events[1].Detail != "model_not_found" || strings.Contains(events[1].Text, "secret-key") || events[1].Kind != "error" || events[1].RequestID != "a" || events[2].Text != "ok" {
		t.Fatal(events, err)
	}
	s := Session{id: "native", turn: "a", codex: true, events: make(chan Event, 1)}
	s.codexUpdate(frame{Method: "turn/completed", Params: object{"threadId": "native", "turn": object{"id": "a", "status": "failed", "error": object{"codexErrorInfo": "modelNotFound"}}}})
	if e := <-s.events; e.ItemID == "" || e.ItemID != events[1].ItemID || e.Text != events[1].Text {
		t.Fatal(e, events)
	}
}

func TestSessionThreadResources(t *testing.T) {
	for _, name := range []string{"cursor", "stub", "opencode"} {
		c := Config{Harness: name, Mode: "exec", Env: []string{`OPENCODE_CONFIG_CONTENT={"mcp":{"tb_tools":{}}}`}}
		if err := c.ValidateResources(SkillBridgeRequest{MCP: []MCPServer{{Name: "tools", Command: "/bin/true"}}}); err == nil {
			t.Fatal(name, "accepted unsupported or conflicting server")
		}
	}
	for _, resume := range []bool{false, true} {
		c := processFixture(t, "codex", "session", skillServer)
		c.Env = append(c.Env, "CASE=legacy")
		if resume {
			c.SessionID = "native"
		}
		req := skillBridgeRequest("codex")
		req.RequiredSkills = []string{"code-review"}
		if !resume {
			req.ImageSkillsDir = "/" + strings.Repeat("x", 8100)
		}
		_, err := c.PrepareImage(t.Context(), c.CWD, "", !resume, req)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Open(t.Context(), c)
		if err == nil {
			s.Close()
		}
		if !errors.Is(err, ErrUnsupported) {
			t.Fatal("missing selected skill", err)
		}
		if _, err := os.Stat(filepath.Join(c.CWD, "start")); !os.IsNotExist(err) {
			t.Fatal("sent truncated catalog")
		}
	}
}

func TestSessionThreadResourcesNoInheritance(t *testing.T) {
	c := Config{Harness: "stub", Mode: "exec", Env: []string{"TARIBOY_SKILLS_DIR=/other/thread", "HOME=/home/operator"}}
	if _, err := c.PrepareImage(t.Context(), t.TempDir(), "hello", true, SkillBridgeRequest{}); err != nil {
		t.Fatal(err)
	}
	if c.env("TARIBOY_SKILLS_DIR") != "" || c.env("HOME") != "/home/operator" {
		t.Fatal(c.Env)
	}
}
