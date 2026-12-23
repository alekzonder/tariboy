package cli

import (
	"cmp"
	"encoding/json"
	"maps"
	"strings"
	"time"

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
	m.menu("Workspace · "+m.config.Context, items)
	for _, key := range m.commands.Paths() {
		if sectionFor(key) != "" {
			m.top().extra = append(m.top().extra, m.command(key, nil))
		}
	}
	return nil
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
	case "Settings":
		for _, key := range []string{"config show", "config validate", "paths", "doctor", "version", "completion bash", "update", "rollback"} {
			items = append(items, m.command(key, nil))
		}
		return m.menu(name, items)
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

func (m *workspace) records(title, key string, params map[string]string) tea.Cmd {
	args := formArgs(m.commands[key].Definition, nil, params)
	reader := workspace{ctx: m.ctx, opts: m.opts, commands: m.commands}
	run := reader.runner(key, args, true)
	return m.loadPage(title, func() apply {
		data, err := run()
		var rows []json.RawMessage
		if err == nil {
			err = json.Unmarshal(data, &rows)
		}
		next := reader.nextRecords(key, params, rows)
		return func() tea.Cmd {
			if err != nil {
				return m.showText(title, err.Error())
			}
			cmd := m.rowMenu(title, key, params, rows)
			if next != nil {
				p := m.top()
				p.items = append(p.items, choice{"Next page", "Esc returns to this page", func() tea.Cmd { return m.records(title, key, next) }})
			}
			return cmd
		}
	})
}

// A page can end at the byte limit even with fewer than 100 records.
func (m *workspace) nextRecords(key string, params map[string]string, rows []json.RawMessage) map[string]string {
	if len(rows) == 0 {
		return nil
	}
	cursor := "after"
	switch key {
	case "operation list":
		cursor = "before"
	case "iteration list", "mail list":
	default:
		return nil
	}
	last := recordOf(rows[len(rows)-1]).fields()["id"]
	if last == "" || last == params[cursor] {
		return nil
	}
	next := map[string]string{}
	maps.Copy(next, params)
	next[cursor] = last
	args := formArgs(m.commands[key].Definition, nil, next)
	data, err := m.runner(key, args, true)()
	var more []json.RawMessage
	if err == nil && json.Unmarshal(data, &more) == nil && len(more) == 0 {
		return nil
	}
	return next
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

	return m.menu(title, choices)
}

func rowLabel(key string, r map[string]string) (string, string) {
	switch key {
	case "mail list":
		return "#" + r["id"] + "  " + cmp.Or(r["subject"], r["text"]), r["from"] + " → " + r["to"] + "  " + r["status"]
	case "image list":
		return r["name"] + "  " + r["tags"], r["digest"]
	case "module list":
		return r["name"], "enabled " + r["enabled"] + "  running " + r["running"]
	case "operation list":
		return "#" + r["id"] + "  " + r["title"], r["status"] + "  " + r["stage"]
	case "iteration list":
		stamp := r["started_at"]
		if t, err := time.Parse(time.RFC3339, stamp); err == nil {
			stamp = t.Local().Format("Jan 02 15:04:05")
			if end, err := time.Parse(time.RFC3339, r["ended_at"]); err == nil {
				stamp += " · " + end.Sub(t).Round(time.Second).String()
			}
		}
		return r["status"] + "  " + r["trigger"] + "  " + stamp, strings.TrimSpace(r["harness"] + " " + r["execution_mode"] + " · " + short(r["id"], 10))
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
		var it core.Iteration
		if json.Unmarshal(data, &it) == nil && it.ID != "" {
			items = m.iterationActions(it)
			items = append(items, m.inspectAction("transcript", map[string]string{"agent": it.Agent, "iteration": it.ID}))
			m.menu(title, items)
			m.top().actions = true
			return nil
		}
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
	ctx, c := m.ctx, m.config
	return m.loadPage(group, func() apply {
		bindings, err := remote.Discover(ctx, c, group)
		return func() tea.Cmd {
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
		}
	})
}
