// Package cli shares the command schema between the provider, ttasks and discovery.
package cli

import (
	"strings"

	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

const expectedVersionFlag = "expected-version"

func field(key, help string) commandkit.Field {
	f := commandkit.Field{Key: key, Name: strings.ReplaceAll(key, "_", "-"), Help: help, Type: "string"}
	switch key {
	case "limit", "offset":
		f.Type = "int"
	case "version", "importance":
		f.Type = "int64"
	case "priority":
		f.Enum = []string{"P0", "P1", "P2", "P3"}
	case "reply_mode":
		f.Enum = []string{"manual", "semi", "automatic"}
	case "operation":
		f.Enum = []string{"add", "remove"}
	}
	return f
}
func arg(key, help string) commandkit.Field {
	f := field(key, help)
	f.Positional = true
	f.Required = true
	return f
}

func Manifest() moduleproto.Manifest {
	m := moduleproto.Manifest{Name: "tasks", Version: "1.0", Protocol: moduleproto.Protocol, Binary: "tariboy-module-tasks", CallerContext: true,
		Assets: map[string]string{"ui": "assets/ui"},
		Events: []string{"created", "updated", "commented", "changed"},
		Permissions: moduleproto.Permissions{
			Methods:       []string{"core.agent.snapshot", "core.mail.send", "core.mail.list", "core.event.publish"},
			Subscriptions: []string{"core.agent.created", "core.agent.updated", "core.agent.removed", "core.agent.started", "core.agent.stopped", "core.iteration.finished"},
		}}
	service := moduleproto.Service{Name: "items"}
	program := moduleproto.Program{Name: "ttasks"}
	bind := func(name, summary string, fields ...commandkit.Field) {
		service.Methods = append(service.Methods, name)
		b := moduleproto.Binding{Name: name, Method: "items." + name}
		switch name {
		case "queue-create", "queue-mode", "owners", "pin", "reset":
		default:
			m.Tools = append(m.Tools, b)
			program.Tools = append(program.Tools, name)
		}
		b.Command = &commandkit.Command{Path: "tasks." + name, Summary: summary, Model: "request", Fields: fields}
		if name == "create" {
			b.Command.Description = "Use an existing queue prefix such as DEV. The queue assigns the next task key automatically."
			b.Command.Examples = []string{
				"tariboy tasks create DEV 'Check timeouts' --assignee alice",
				"tariboy tasks create DEV 'Reproduce the delay' --parent DEV-2",
			}
			b.Command.Related = []string{"tasks.queues", "tasks.queue-create", "tasks.assign"}
		}
		if name == "queue-mode" {
			b.Command.Description = "Manual leaves status unchanged. Semi (default) resumes a task paused with outstanding requests. Automatic also pauses open or in-progress tasks on the first request. Even comment-only participants can trigger these status changes."
		}
		if name == "list" {
			b.Command.Output = &commandkit.Output{Columns: []commandkit.Column{
				{Field: "key"}, {Field: "priority"}, {Field: "importance"}, {Field: "status"}, {Field: "assignee"}, {Field: "waiting_for"}, {Field: "title", Truncate: true},
			}}
		}
		m.Commands = append(m.Commands, b)
	}
	queue := arg("queue", "Queue prefix, e.g. DEV (1–32 characters, A–Z first, then A–Z or 0–9)")
	key := arg("key", "Task key, e.g. DEV-42")
	agent := arg("agent", "Agent login")
	op := arg("operation", "Add or remove a login")
	version := field("version", "Expected task version (ttasks fetches the latest if omitted)")
	version.Name = expectedVersionFlag
	description := field("description", "Task description")
	priority := field("priority", "P0 is highest, default P2")
	importance := field("importance", "Lower first within priority, default 0")
	parent := field("parent", "Parent task key in the same queue, e.g. DEV-2")
	assignee := field("assignee", "Assigned agent login")
	status := field("status", "open, in_progress, waiting, waiting_subtasks, done or cancelled")
	limit, offset := field("limit", "Page size (default 50, maximum 100)"), field("offset", "Skip this many results")
	request := field("request_id", "Unique retry key for this operation")
	bind("queues", "List visible queues", limit, offset)
	bind("queue-create", "Create a queue", queue)
	bind("queue-mode", "Set queue reply mode (customer only)", queue, arg("reply_mode", "How requests and replies affect task status"))
	bind("owners", "Change queue ownership", queue, op, agent)
	bind("create", "Create a task or subtask", queue, arg("title", "Task title"), description, parent, assignee, priority, importance, request)
	waitingFor := field("waiting_for", "Reply recipient without @, e.g. bob, customer or agent:customer")
	bind("list", "List visible tasks by priority and importance", field("queue", queue.Help), parent, assignee, status, waitingFor, limit, offset)
	bind("show", "Read a task", key)
	bind("update", "Edit a task or explicitly set its status", key, field("title", "Task title"), description, status, priority, importance, version)
	bind("done", "Complete a task", key, version)
	bind("assign", "Assign an agent (empty login clears)", key, agent, version)
	bind("move", "Move a subtree (empty parent moves to root)", key, arg("parent", "New parent key"), field("queue", "Destination queue for an operator transfer (keeps task keys)"), version)
	bind("access", "Change explicit comment access", key, op, agent, request)
	bind("comment", "Reply and request answers from @mentions", key, arg("text", "Comment body"), request)
	bind("comments", "Read the discussion", key, limit, offset)
	version.Required = true
	bind("dismiss", "Dismiss a reply request without revoking access", key, arg(waitingFor.Key, waitingFor.Help), version)
	who := agent
	who.Required = false
	bind("goal", "Read current goal (operator supplies login)", who)
	bind("pin", "Pin an assigned task", agent, key)
	bind("reset", "Resume automatic selection", agent)
	service.Methods = append(service.Methods, "revision")
	m.Services = []moduleproto.Service{service}
	m.Programs = []moduleproto.Program{program}
	return m
}
