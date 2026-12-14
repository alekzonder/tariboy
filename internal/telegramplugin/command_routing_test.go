package telegramplugin

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRunCommandRouting(t *testing.T) {
	const invalid = "Unknown or invalid command. Use /help."
	call := func(command string, params map[string]any) *daemonCall {
		return &daemonCall{command: command, params: params}
	}
	for name, tc := range map[string]struct {
		raw, agent string
		reply      string
		errText    string
		call       *daemonCall
	}{
		"agents":               {raw: "/agents", reply: "OK", call: call("agent.ps", nil)},
		"agents in topic":      {raw: "/agents", agent: "worker", reply: invalid},
		"agent no args":        {raw: "/agent", reply: invalid},
		"agent one arg":        {raw: "/agent show", reply: invalid},
		"agent in topic":       {raw: "/agent show worker", agent: "worker", reply: invalid},
		"agent unknown verb":   {raw: "/agent drop worker", reply: invalid},
		"agent create":         {raw: "/agent create w basic:latest", reply: "OK", call: call("agent.run", map[string]any{"name": "w", "image": "basic:latest"})},
		"agent create short":   {raw: "/agent create w", reply: invalid},
		"agent create long":    {raw: "/agent create w i x", reply: invalid},
		"agent show":           {raw: "/agent show a/b", reply: "OK", call: call("agent.inspect", map[string]any{"name": "a/b"})},
		"agent show long":      {raw: "/agent show w x", reply: invalid},
		"agent set":            {raw: "/agent set w alias The Worker", reply: "OK", call: call("agent.alias.set", map[string]any{"name": "w", "value": "The Worker"})},
		"agent image":          {raw: "/agent set w image basic:latest", reply: "OK", call: call("agent.reprovision", map[string]any{"name": "w", "image": "basic:latest"})},
		"agent interactive":    {raw: "/agent set w interactive false", reply: "OK", call: call("agent.interactive", map[string]any{"name": "w", "value": false})},
		"loop timeout":         {raw: "/agent set w hard-timeout 42", reply: "OK", call: call("loop.hard-timeout", map[string]any{"name": "w", "value": 42})},
		"loop error":           {raw: "/agent set w on-error stop", reply: "OK", call: call("loop.on-error", map[string]any{"name": "w", "value": "stop"})},
		"agent set short":      {raw: "/agent set w alias", reply: invalid},
		"agent set bad field":  {raw: "/agent set w loop false", errText: "field is not editable from Telegram"},
		"agent set double gap": {raw: "/agent  set w alias x", errText: "field is not editable from Telegram"},
		"start by name":        {raw: "/start w", reply: "OK", call: call("agent.start", map[string]any{"name": "w"})},
		"stop by name":         {raw: "/stop w", reply: "OK", call: call("agent.stop", map[string]any{"name": "w"})},
		"kill literal name":    {raw: "/kill a/b", reply: "OK", call: call("agent.kill", map[string]any{"name": "a/b"})},
		"start no name":        {raw: "/start", reply: invalid},
		"start two names":      {raw: "/start a b", reply: invalid},
		"start in topic":       {raw: "/start", agent: "worker", reply: "OK", call: call("agent.start", map[string]any{"name": "worker"})},
		"start other in topic": {raw: "/start other", agent: "worker", reply: invalid},
		"tasks all":            {raw: "/tasks", reply: "OK", call: call("tasks.list", nil)},
		"tasks two names":      {raw: "/tasks a b", reply: invalid},
		"tasks one name":       {raw: "/tasks a&b", reply: "OK", call: call("tasks.list", map[string]any{"scope_agent": "a&b"})},
		"tasks in topic":       {raw: "/tasks", agent: "worker", reply: "OK", call: call("tasks.list", map[string]any{"scope_agent": "worker"})},
		"tasks other in topic": {raw: "/tasks other", agent: "worker", reply: invalid},
		"task dispatches":      {raw: "/task show K-1", reply: "OK", call: call("tasks.get", map[string]any{"key": "K-1"})},
		"task create in topic": {raw: "/task create K Fix this", agent: "worker", reply: "OK", call: call("tasks.create", map[string]any{"queue": "K", "assignee": "worker", "title": "Fix this", "idempotency_key": "telegram:1"})},
		"task comment":         {raw: "/task comment K-1 See this", reply: "OK", call: call("tasks.comments.add", map[string]any{"key": "K-1", "body": "See this", "idempotency_key": "telegram:1"})},
		"task incomplete":      {raw: "/task show", reply: invalid},
		"unknown":              {raw: "/nope", reply: invalid},
		"unknown in topic":     {raw: "/nope", agent: "worker", reply: invalid},
	} {
		t.Run(name, func(t *testing.T) {
			daemon := &fakeDaemon{}
			server := NewServer(nil, nil, daemon)
			fields := strings.Fields(tc.raw)
			reply, err := server.runCommand(context.Background(), strings.TrimPrefix(fields[0], "/"), fields[1:], tc.raw, tc.agent, 1)
			if tc.errText != "" {
				if err == nil || err.Error() != tc.errText {
					t.Fatalf("err = %v, want %q", err, tc.errText)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if reply != tc.reply {
				t.Fatalf("reply = %q, want %q", reply, tc.reply)
			}
			if tc.call == nil {
				if len(daemon.calls) != 0 {
					t.Fatalf("calls = %#v", daemon.calls)
				}
				return
			}
			if len(daemon.calls) != 1 || !reflect.DeepEqual(daemon.calls[0], *tc.call) {
				t.Fatalf("calls = %#v, want %#v", daemon.calls, *tc.call)
			}
		})
	}
}

func TestRunCommandHelpAndUnavailableDaemon(t *testing.T) {
	server := NewServer(nil, nil)
	for agent, want := range map[string][]string{"": managementHelp, "worker": agentHelp} {
		got, err := server.runCommand(context.Background(), "help", nil, "/help", agent, 1)
		if err != nil || got != strings.Join(want, "\n") {
			t.Fatalf("help for %q = %q, %v", agent, got, err)
		}
	}
	for _, command := range []string{"agents", "nope"} {
		if _, err := server.runCommand(context.Background(), command, nil, "/"+command, "", 1); err == nil || err.Error() != "daemon API unavailable" {
			t.Fatalf("%s err = %v", command, err)
		}
	}
}

func TestRunCommandReturnsDaemonError(t *testing.T) {
	callErr := errors.New("daemon down")
	server := NewServer(nil, nil, &scriptedDaemon{fakeDaemon: &fakeDaemon{}, callErr: callErr})
	for _, raw := range []string{"/agents", "/agent show w", "/start w", "/tasks"} {
		fields := strings.Fields(raw)
		reply, err := server.runCommand(context.Background(), strings.TrimPrefix(fields[0], "/"), fields[1:], raw, "", 1)
		if !errors.Is(err, callErr) || reply != "" {
			t.Fatalf("%s: reply=%q err=%v", raw, reply, err)
		}
	}
}

func TestTaskUpdateUsesCurrentRevision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ raw, field, value string }{
		{"/task assign K-1", "assignee", "worker"},
		{"/task status K-1 done", "status", "done"},
	} {
		d := &fakeDaemon{callResult: map[string]any{"revision": 7}}
		s := NewServer(nil, nil, d)
		_, err := s.runCommand(t.Context(), "task", strings.Fields(tc.raw)[1:], tc.raw, "worker", 42)
		want := []daemonCall{
			{command: "tasks.get", params: map[string]any{"key": "K-1"}},
			{command: "tasks.update", params: map[string]any{"key": "K-1", "revision": int64(7), tc.field: tc.value}},
		}
		if err != nil || !reflect.DeepEqual(d.calls, want) {
			t.Fatalf("%s: calls=%#v, err=%v", tc.raw, d.calls, err)
		}
	}
}
