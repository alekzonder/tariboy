package bundled

import (
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// CommandPolicy pins the destination and identifies replies that acknowledge
// a committed change. An empty owner selects a core command.
type CommandPolicy struct {
	Owner    string
	Mutation bool
	fields   map[string]any
}

// Registry binding retains unknown fields and converts scalar types. Accept
// only the JSON fields and types sent by the forum commands.
var telegramCommands = map[string]CommandPolicy{
	"agent.ps":           {},
	"agent.run":          {"", true, map[string]any{"name": "", "image": ""}},
	"agent.inspect":      {"", false, map[string]any{"name": ""}},
	"agent.start":        {"", true, map[string]any{"name": ""}},
	"agent.stop":         {"", true, map[string]any{"name": ""}},
	"agent.kill":         {"", true, map[string]any{"name": ""}},
	"agent.alias.set":    {"", true, map[string]any{"name": "", "value": ""}},
	"agent.reprovision":  {"", true, map[string]any{"name": "", "image": ""}},
	"agent.harness":      {"", true, map[string]any{"name": "", "value": ""}},
	"agent.model":        {"", true, map[string]any{"name": "", "value": ""}},
	"agent.effort":       {"", true, map[string]any{"name": "", "value": ""}},
	"agent.cwd":          {"", true, map[string]any{"name": "", "value": ""}},
	"agent.interactive":  {"", true, map[string]any{"name": "", "value": false}},
	"loop.interval":      {"", true, map[string]any{"name": "", "value": 0}},
	"loop.timeout":       {"", true, map[string]any{"name": "", "value": 0}},
	"loop.hard-timeout":  {"", true, map[string]any{"name": "", "value": 0}},
	"loop.max-idle":      {"", true, map[string]any{"name": "", "value": 0}},
	"loop.on-timeout":    {"", true, map[string]any{"name": "", "value": ""}},
	"loop.on-error":      {"", true, map[string]any{"name": "", "value": ""}},
	"tasks.list":         {"tasks", false, map[string]any{"scope_agent": ""}},
	"tasks.get":          {"tasks", false, map[string]any{"key": ""}},
	"tasks.create":       {"tasks", true, map[string]any{"queue": "", "title": "", "assignee": "", "idempotency_key": ""}},
	"tasks.update":       {"tasks", true, map[string]any{"key": "", "revision": 0, "assignee": "", "status": ""}},
	"tasks.comments.add": {"tasks", true, map[string]any{"key": "", "body": "", "idempotency_key": ""}},
}

func TelegramCommand(cmd modproto.TelegramCommand) (CommandPolicy, bool) {
	p, ok := telegramCommands[cmd.Command]
	if !ok || cmd.Params == nil {
		return CommandPolicy{}, false
	}
	for key, value := range cmd.Params {
		switch p.fields[key].(type) {
		case string:
			_, ok = value.(string)
		case bool:
			_, ok = value.(bool)
		case int:
			n, number := value.(int64)
			// Module handlers decode JSON numbers as float64. Never round a revision.
			ok = number && (p.Owner == "" || int64(float64(n)) == n)
		default:
			ok = false
		}
		if !ok {
			return CommandPolicy{}, false
		}
	}
	return p, true
}
