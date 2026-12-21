package cli

import (
	"cmp"
	"encoding/json"
	"maps"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
)

type record map[string]json.RawMessage

func recordOf(v any) record {
	b, _ := json.Marshal(v)
	var r record
	_ = json.Unmarshal(b, &r)
	return r
}

func (r record) fields() map[string]string {
	result := map[string]string{}
	for k, v := range r {
		var s string
		if json.Unmarshal(v, &s) != nil {
			s = string(v)
		}
		result[k] = s
	}
	return result
}

func sectionFor(key string) string {
	group, _, _ := strings.Cut(key, " ")
	switch group {
	case "thread":
		return "Threads"
	case "iteration", "agent":
		return "Agents"
	case "mail":
		return "Mail"
	case "image":
		return "Images"
	case "module":
		return "Modules"
	case "operation":
		return "Operations"
	case "harness":
		return "Harnesses"
	case "rpc":
		return "RPC"
	case "transcript":
		return "Usage & audit"
	case "daemon":
		if key == "daemon usage" || key == "daemon reindex" {
			return "Usage & audit"
		}
		return "Daemon"
	case "config", "doctor", "paths", "version", "update", "rollback", "completion":
		return "Settings"
	}
	if isAccessCommand(group) {
		return "Access"
	}
	return ""
}

func (m *workspace) command(key string, params map[string]string) choice {
	return choice{key, m.commands[key].Definition.Summary, func() tea.Cmd { return m.form(key, params) }}
}

func (m *workspace) sections() tea.Cmd {
	var items []choice
	for _, name := range []string{"Mail", "Images", "Modules", "Operations", "Access", "Settings", "Daemon", "Harnesses", "Usage & audit", "RPC", "Threads", "Agents"} {
		items = append(items, choice{name, sectionHint[name], func() tea.Cmd { return m.section(name) }})
	}
	return m.menu("Workspace · "+m.config.Context, items)
}

var sectionHint = map[string]string{
	"Mail": "Inbox, sent and new letters", "Images": "Inspect, build and assign", "Modules": "Providers, permissions and installed commands",
	"Operations": "Jobs, progress, logs and cleanup", "Access": "Profiles, users, passwords, certificates and tokens", "Settings": "Configuration, diagnostics and releases",
	"Daemon": "Local status, logs and lifecycle", "Usage & audit": "Proxy usage, transcripts and reindexing", "RPC": "Discover, describe, call or watch",
	"Harnesses": "Installed programs and capabilities", "Threads": "Conversation commands", "Agents": "Agent and iteration commands",
}

func (m *workspace) section(name string) tea.Cmd {
	var items []choice
	list := func(label, key string, params map[string]string) {
		items = append(items, choice{label, m.commands[key].Definition.Summary, func() tea.Cmd { return m.records(label, key, params) }})
	}
	switch name {
	case "Mail":
		list("Inbox", "mail list", nil)
		list("Sent", "mail list", map[string]string{"sent": "true"})
	case "Images":
		list("Published images", "image list", nil)
	case "Modules":
		list("Installed modules", "module list", nil)
	case "Operations":
		list("Recent operations", "operation list", nil)
	case "Access":
		for _, group := range []string{"context", "user", "cert", "token", "session"} {
			list("Browse "+group+"s", group+" list", nil)
		}
	case "Harnesses":
		list("Session harnesses", "harness list", nil)
	}
	for _, key := range m.commands.Paths() {
		if sectionFor(key) == name {
			items = append(items, m.command(key, nil))
		}
	}
	return m.menu(name, items)
}

func (m *workspace) actions() tea.Cmd {
	s := m.current()
	if s.id == "" {
		return m.sections()
	}
	var items []choice
	add := func(keys []string, p map[string]string) {
		for _, key := range keys {
			items = append(items, m.command(key, p))
		}
	}
	if t, ok := s.settings.(core.Thread); ok {
		for _, request := range t.Permissions {
			for _, answer := range request.Choices {
				v := map[string]string{"id": s.id, "permission": request.PermissionID, "choice": answer}
				items = append(items, choice{answer + " · " + request.Text, request.PermissionID, func() tea.Cmd { return m.form("thread respond", v) }})
			}
		}
		add([]string{"thread history", "thread get", "thread cancel", "thread unload", "thread remove"}, map[string]string{"id": s.id})
		add([]string{"transcript", "daemon usage"}, map[string]string{"thread": s.id})
	} else if s.kind == "agent" {
		p := map[string]string{"name": s.id}
		items = append(items, choice{"Iterations", "Select a run", func() tea.Cmd { return m.records("Iterations", "iteration list", p) }})
		if m.iteration.ID != "" {
			items = append(items, m.iterationActions(m.iteration.ID)...)
		}
		add([]string{"agent get", "iteration start", "agent start", "agent stop", "agent assign", "agent session reset", "agent remove"}, p)
		add([]string{"mail send"}, map[string]string{"to": "agent:" + s.id})
		add([]string{"daemon usage"}, map[string]string{"agent": s.id})
	}
	items = append(items, choice{"Edit settings", "F6", m.settings})
	return m.menu(s.title+" · Actions", items)
}

func (m *workspace) iterationActions(id string) []choice {
	var items []choice
	for _, key := range []string{"iteration get", "iteration logs", "iteration history", "iteration cancel", "iteration status", "iteration attach", "iteration screen", "iteration send-keys", "iteration resize", "iteration send"} {
		items = append(items, m.command(key, map[string]string{"id": id}))
	}
	return append(items, m.command("transcript", map[string]string{"agent": m.selected.id, "iteration": id}))
}

func (m *workspace) records(title, key string, params map[string]string) tea.Cmd {
	args := formArgs(m.commands[key].Definition, nil, params)
	run := m.runner(key, args, true)
	parent := m.top()
	m.notice = "Loading " + title + "…"
	return func() tea.Msg {
		data, err := run()
		var rows []json.RawMessage
		if err == nil {
			err = json.Unmarshal(data, &rows)
		}
		return apply(func() tea.Cmd {
			if parent != m.top() {
				return nil
			}
			m.notice = ""
			if err != nil {
				return m.showText(title, err.Error())
			}
			return m.rowMenu(title, key, params, rows)
		})
	}
}

func (m *workspace) rowMenu(title, key string, params map[string]string, rows []json.RawMessage) tea.Cmd {
	var choices []choice
	for _, row := range rows {
		fields := recordOf(row).fields()
		if key == "context list" {
			var name string
			_ = json.Unmarshal(row, &name)
			fields["name"] = name
		}
		if key == "module list" {
			fields["name"] = recordOf(json.RawMessage(fields["manifest"])).fields()["name"]
		}
		label, detail := rowLabel(key, fields)
		choices = append(choices, choice{label, detail, func() tea.Cmd { return m.recordActions(key, fields, row) }})
	}
	if len(rows) > 0 {
		last := recordOf(rows[len(rows)-1]).fields()
		next := map[string]string{}
		maps.Copy(next, params)
		switch key {
		case "operation list":
			next["before"] = last["id"]
		case "iteration list", "mail list":
			next["after"] = last["id"]
		default:
			return m.menu(title, choices)
		}
		choices = append(choices, choice{"Next page", "Esc returns to this page", func() tea.Cmd { return m.records(title, key, next) }})
	}
	return m.menu(title, choices)
}

func rowLabel(key string, r map[string]string) (string, string) {
	switch key {
	case "mail list":
		return "#" + r["id"] + "  " + cmp.Or(r["subject"], r["text"]), r["from"] + " → " + r["to"] + "  " + r["status"]
	case "image list":
		return r["name"] + "  " + r["image_version"], r["digest"]
	case "module list":
		return r["name"], "enabled " + r["enabled"] + "  running " + r["running"]
	case "operation list":
		return "#" + r["id"] + "  " + r["title"], r["status"] + "  " + r["stage"]
	case "iteration list":
		return r["status"] + "  " + r["trigger"] + "  " + r["started_at"], r["id"]
	case "harness list":
		return cmp.Or(r["Harness"], r["name"], r["Name"]), "Installed " + r["Installed"]
	default:
		return strings.TrimSpace(r["user"] + "  " + r["name"]), r["id"]
	}
}

func (m *workspace) recordActions(key string, r map[string]string, data json.RawMessage) tea.Cmd {
	title, _ := rowLabel(key, r)
	items := []choice{{"Details", "View record", func() tea.Cmd {
		var out strings.Builder
		if err := output.New(&out, false, true, nil).Encode(data); err != nil {
			return m.showText(title, "Record unavailable")
		}
		return m.showText(title, out.String())
	}}}
	commands := map[string][]string{
		"context list": {"context show", "context use", "context replace", "context delete"},
		"user list":    {"user reset-password", "user delete", "cert issue", "token create", "cert list", "token list", "session list"},
		"cert list":    {"cert revoke"}, "token list": {"token revoke"}, "session list": {"session revoke"},
		"mail list": {"mail read", "mail reply"}, "image list": {"image inspect", "agent assign"},
		"operation list": {"operation inspect", "operation follow", "operation logs", "operation cancel"},
		"harness list":   {"harness inspect"}, "module list": {"module inspect", "module logs", "module enable", "module disable", "module restart", "module uninstall"},
	}
	switch key {
	case "iteration list":
		items = append(items, m.iterationActions(r["id"])...)
	case "mail list":
		items = append(items, choice{"Conversation", "Related letters", func() tea.Cmd { return m.records("Conversation", key, map[string]string{"thread": r["thread"]}) }})
	case "module list":
		items = append(items, choice{"Module commands", "Discover active bindings", func() tea.Cmd { return m.discover(r["name"]) }})
	}
	for _, cmd := range commands[key] {
		p := map[string]string{"id": r["id"], "name": r["name"], "user": r["user"]}
		if key == "image list" {
			p = map[string]string{"ref": r["digest"]}
		}
		if key == "harness list" {
			p["name"] = title
		}
		items = append(items, m.command(cmd, p))
	}
	return m.menu(title, items)
}

func (m *workspace) discover(group string) tea.Cmd {
	ctx, c, parent := m.ctx, m.config, m.top()
	return func() tea.Msg {
		bindings, err := remote.Discover(ctx, c, group)
		return apply(func() tea.Cmd {
			if m.top() != parent {
				return nil
			}
			if err != nil {
				return m.showText(group, execution(options{}, err).Error())
			}
			var items []choice
			m.commands = maps.Clone(m.commands)
			for _, key := range bindings.Paths() {
				m.commands[key] = bindings[key]
				items = append(items, m.command(key, nil))
			}
			return m.menu(group, items)
		})
	}
}
