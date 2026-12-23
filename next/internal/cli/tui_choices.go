package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

var permissions = map[string]struct{ label, detail string }{
	"":               {"Native default", "Use harness sandbox and approval settings"},
	"yolo":           {"Full access", "Full access · no sandbox or approvals"},
	"never":          {"Never ask", "Keep sandbox · never request approval"},
	"approve-for-me": {"Automatic review", "Workspace write · automatic review"},
	"on-request":     {"Ask on request", "Keep sandbox · ask when Codex requests"},
	"untrusted":      {"Review untrusted commands", "Keep sandbox · ask on untrusted commands"},
	"on-failure":     {"Ask after failure", "Ask to retry outside the sandbox on failure"},
	"default":        {"Standard approvals", "Keep sandbox · ask for restricted tools"},
	"plan":           {"Plan only", "Keep sandbox · plan only, no edits"},
	"acceptEdits":    {"Allow file edits", "Keep sandbox · auto-approve file edits"},
	"dontAsk":        {"Deny when prompted", "Keep sandbox · deny tools needing approval"},
}

var settingLabels = map[string]string{
	"name": "Name", "id": "Thread ID", "image": "Image", "harness": "Harness",
	"cwd": "Directory", "model": "Model", "title": "Title", "effort": "Effort",
	"prompt": "Instructions", "execution_mode": "Execution mode", "session_policy": "Session policy",
	"interval_seconds": "Run interval", "timeout_seconds": "Timeout", "capabilities": "Image grants",
	"permission_mode": "Permissions", "harness_options": "Harness options",
}

var modeLabels = map[string]string{
	"session": "Session", "exec": "One command (exec)", "tmux": "Terminal (tmux)",
	"fresh": "Fresh each run", "persistent": "Resume (persistent)",
}

func (f *commandForm) defaultMode(key string) string {
	switch key {
	case "execution_mode":
		if f.key == "agent create" && f.values["harness"] != "" {
			return harnesskit.DefaultExecutionMode(f.values["harness"])
		}
	case "session_policy":
		if f.mode() == "session" {
			return "fresh"
		}
	}
	return ""
}

func (f *commandForm) selectedValue(field ck.Field) string {
	if v := f.input.Value(); v != "" {
		return v
	}
	if len(field.Default) > 0 {
		var value any
		if json.Unmarshal(field.Default, &value) == nil {
			return fmt.Sprint(value)
		}
	}
	return f.defaultMode(field.Key)
}

type fieldOptions struct {
	values        []string
	help, command string
	params        map[string]string
}

func (f *commandForm) mode() string {
	if strings.HasPrefix(f.key, "thread ") {
		return "session"
	}
	if f.key == "agent create" && f.values["execution_mode"] == "" {
		return harnesskit.DefaultExecutionMode(f.values["harness"])
	}
	return cmp.Or(f.values["execution_mode"], "exec")
}

func (f *commandForm) fieldOptions(field ck.Field) fieldOptions {
	o := fieldOptions{values: field.Enum, help: field.Help}
	if field.Type == "bool" {
		o.values = []string{"true", "false"}
	}
	if field.Repeatable {
		o.help += " · JSON array"
	}
	if f.key == "iteration send-keys" && field.Key == "items" {
		o.help = "Type text or JSON · F7 append key"
	}
	if f.key == "agent assign" && field.Key == "ref" {
		o.command = "image list"
	}
	if !f.grouped() {
		return o
	}
	name := f.values["harness"]
	mode := f.mode()
	switch field.Key {
	case "image":
		o.command = "image list"
	case "capabilities":
		ref := f.values["image"]
		if ref == f.initial["image"] {
			ref = cmp.Or(f.initial["digest"], ref)
		}
		if ref != "" {
			o.command = "image inspect"
			o.params = map[string]string{"ref": ref}
		} else {
			o.help = "Choose an image first · JSON array"
		}
	case "harness":
		if mode == "session" && (f.key != "agent create" || f.values["execution_mode"] != "") {
			o.values = []string{"claude", "codex", "opencode"}
		}
	case "execution_mode":
		if caps, err := harnesskit.Catalog(name, "exec"); err == nil {
			o.values = caps.Modes
		}
	case "session_policy":
		if mode != "session" {
			o.values = nil
			o.help = "Select Session under Run to resume context"
		}
	case "permission_mode", "model", "effort":
		return f.harnessOptions(field, mode, name)
	}
	return o
}

func (f *commandForm) harnessOptions(field ck.Field, mode, name string) fieldOptions {
	if field.Key == "permission_mode" && mode != "session" {
		return fieldOptions{help: "Select Session under Run to set permissions"}
	}
	caps, err := harnesskit.Catalog(name, mode)
	if err != nil {
		return fieldOptions{help: "Choose a compatible harness and execution mode"}
	}
	spec := caps.Fields[field.Key]
	if spec.Support == harnesskit.Unsupported {
		return fieldOptions{help: "Unsupported by " + name + " in " + mode}
	}
	if field.Key == "permission_mode" {
		if len(spec.Values) == 0 {
			return fieldOptions{help: "Enter an ACP mode ID · blank uses the native default"}
		}
		return fieldOptions{values: spec.Values, help: "Blank uses the native default"}
	}
	return fieldOptions{help: field.Help, command: "harness inspect", params: map[string]string{
		"name": name, "mode": mode, "cwd": f.values["cwd"], "model": f.values["model"],
	}}
}

func (o fieldOptions) hint() string {
	if len(o.values) > 0 {
		return "F7 List · Ctrl N · " + strings.Join(o.values, " / ")
	}
	if o.command != "" {
		return "F7 List · " + o.help
	}
	return o.help
}

func (m *workspace) pickSetting(p *page) tea.Cmd {
	o := p.form.options
	if p.form.key == "iteration send-keys" && p.form.def.Fields[p.cursor].Key == "items" {
		return m.keyPicker(p.form)
	}
	if o.command == "" {
		if len(o.values) > 0 {
			return m.settingMenu(p, nil)
		}
		return nil
	}
	run := m.runner(o.command, formArgs(m.commands[o.command].Definition, nil, o.params), true)
	return m.loadPage(o.command, func() apply {
		data, err := run()
		return func() tea.Cmd {
			if err != nil {
				return m.showText(o.command, err.Error())
			}
			return m.settingMenu(p, data)
		}
	})
}

func (m *workspace) settingMenu(p *page, data []byte) tea.Cmd {
	f := p.form
	field := f.def.Fields[p.cursor]
	values := f.options.values
	details := map[string]string{}
	title := f.fieldLabel(field)
	var grants []string
	switch f.options.command {
	case "harness inspect":
		var info struct {
			harnesskit.Capabilities
			Notice string
			Stale  bool
		}
		if err := json.Unmarshal(data, &info); err != nil {
			return m.showText(title, err.Error())
		}
		values = info.Fields[field.Key].Values
		if info.Stale {
			title += " · cached"
		}
		if len(values) == 0 {
			return m.showText(title, cmp.Or(info.Notice, "No suggestions reported. Enter a value manually."))
		}
	case "image list":
		var images []core.Image
		if err := json.Unmarshal(data, &images); err != nil {
			return m.showText(title, err.Error())
		}
		f.imageLabels = details
		for _, img := range images {
			ref := img.Name + "@sha256:" + img.Digest
			values = append(values, ref)
			details[ref] = img.Name
			if len(img.Tags) > 0 {
				details[ref] += ":" + strings.Join(img.Tags, ", ")
			}
		}
	case "image inspect":
		var img core.Image
		if err := json.Unmarshal(data, &img); err != nil {
			return m.showText(title, err.Error())
		}
		values = img.Capabilities
		if f.allGrants(f.input.Value()) {
			grants = slices.Clone(values)
		} else if v := f.input.Value(); v != "" && json.Unmarshal([]byte(v), &grants) != nil {
			return m.showText(title, "Expected a JSON array of capabilities")
		}
	}
	if field.Key == "permission_mode" {
		title += " · " + f.values["harness"]
		if strings.HasPrefix(f.key, "agent ") {
			title += " · Agent denies approval requests"
		}
		values = append([]string{""}, values...)
	}
	return m.openSettingChoices(p, title, values, grants, details)
}

func (m *workspace) openSettingChoices(p *page, title string, values, grants []string, details map[string]string) tea.Cmd {
	f := p.form
	field := f.def.Fields[p.cursor]
	selected := f.selectedValue(field)
	var items []choice
	for _, v := range values {
		label, detail := cmp.Or(v, "Native default"), details[v]
		if field.Key == "permission_mode" {
			label, detail = permissions[v].label, permissions[v].detail
			if v != "" {
				label += " · " + v
			}
		}
		if field.Key == "execution_mode" || field.Key == "session_policy" {
			label, detail = cmp.Or(modeLabels[v], v), v
			if f.input.Value() == "" && v == selected {
				label += " (default)"
			}
		}
		if f.options.command == "image list" {
			label, detail = detail, v
		}
		if field.Key == "capabilities" {
			detail = "Add grant"
			label = "[ ] " + v
			if slices.Contains(grants, v) {
				detail = "Remove grant"
				label = "[x] " + v
			}
		}
		items = append(items, choice{label, detail, func() tea.Cmd {
			if field.Key == "capabilities" {
				if i := slices.Index(grants, v); i >= 0 {
					grants = slices.Delete(grants, i, i+1)
				} else {
					grants = append(grants, v)
				}
				b, _ := json.Marshal(grants)
				v = string(b)
			}
			if v != selected {
				f.chooseValue(p, v)
			}
			m.pages = m.pages[:len(m.pages)-1]
			return f.input.Focus()
		}})
	}
	cmd := m.menu(title, items)
	if i := slices.Index(values, selected); i >= 0 {
		m.top().cursor = i
	}
	return cmd
}

func (f *commandForm) chooseValue(p *page, value string) {
	f.input.SetValue(value)
	if !f.editing {
		f.save(p)
	}
}

func (m *workspace) keyPicker(f *commandForm) tea.Cmd {
	var items []json.RawMessage
	value := f.input.Value()
	if strings.HasPrefix(strings.TrimSpace(value), "[") {
		if json.Unmarshal([]byte(value), &items) != nil {
			m.notice = "Expected a valid list of keys"
			return nil
		}
	} else if value != "" {
		text, _ := json.Marshal(map[string]string{"text": value})
		items = append(items, text)
	}
	var keys []choice
	for _, key := range strings.Fields("Enter Escape Tab BTab Space BSpace Up Down Left Right Home End Insert Delete PageUp PageDown F1 F2 F3 F4 F5 F6 F7 F8 F9 F10 F11 F12 C-c C-d") {
		keys = append(keys, choice{key, "Append to input", func() tea.Cmd {
			entry, _ := json.Marshal(map[string]string{"key": key})
			data, _ := json.Marshal(append(items, entry))
			f.input.SetValue(string(data))
			m.pages = m.pages[:len(m.pages)-1]
			return f.input.Focus()
		}})
	}
	return m.menu("Append terminal key", keys)
}
