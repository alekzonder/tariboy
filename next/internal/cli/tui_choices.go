package cli

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

var codexPermissions = map[string]string{
	"yolo":           "Full access · no sandbox or approvals",
	"never":          "No approval prompts · sandbox unchanged",
	"approve-for-me": "Workspace write · automatic review",
}

type fieldOptions struct {
	values        []string
	help, command string
	params        map[string]string
}

func (f *commandForm) fieldOptions(field ck.Field) fieldOptions {
	o := fieldOptions{values: field.Enum, help: field.Help}
	if field.Type == "bool" {
		o.values = []string{"true", "false"}
	}
	if field.Repeatable {
		o.help += " · JSON array"
	}
	switch f.key {
	case "agent create", "agent update", "thread create", "thread update":
	default:
		return o
	}
	thread := strings.HasPrefix(f.key, "thread ")
	mode := cmp.Or(f.values["execution_mode"], "exec")
	if thread {
		mode = "session"
	} else if f.values["interactive"] == "true" && f.values["execution_mode"] == "" {
		mode = "tmux"
	}
	name := f.values["harness"]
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
		if mode == "session" {
			o.values = []string{"claude", "codex", "opencode"}
		}
	case "execution_mode":
		if caps, err := harnesskit.Catalog(name, "exec"); err == nil {
			o.values = caps.Modes
		}
	case "session_policy":
		if mode != "session" {
			o.values = nil
			o.help = "Set execution-mode to session for persistent context"
		}
	case "permission_mode", "model", "effort":
		return f.harnessOptions(field, mode, name)
	}
	return o
}

func (f *commandForm) harnessOptions(field ck.Field, mode, name string) fieldOptions {
	if field.Key == "permission_mode" && mode != "session" {
		return fieldOptions{help: "Set execution-mode to session for permission-mode"}
	}
	caps, err := harnesskit.Catalog(name, mode)
	if err != nil {
		return fieldOptions{help: "Choose a compatible harness and execution-mode first"}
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
	if o.command == "" {
		if len(o.values) > 0 {
			return m.settingMenu(p, nil)
		}
		return nil
	}
	run := m.runner(o.command, formArgs(m.commands[o.command].Definition, nil, o.params), true)
	m.menu(o.command, []choice{{"Loading choices…", "Esc to cancel", func() tea.Cmd { return nil }}})
	pending := m.top()
	return func() tea.Msg {
		data, err := run()
		return apply(func() tea.Cmd {
			if m.top() != pending {
				return nil
			}
			m.pages = m.pages[:len(m.pages)-1]
			if err != nil {
				return m.showText(o.command, err.Error())
			}
			return m.settingMenu(p, data)
		})
	}
}

func (m *workspace) settingMenu(p *page, data []byte) tea.Cmd {
	f := p.form
	field := f.def.Fields[p.cursor]
	values := f.options.values
	details := map[string]string{}
	title := field.Name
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
		for _, img := range images {
			values = append(values, img.Digest)
			details[img.Digest] = img.Name + "  " + img.ImageVersion + "  " + strings.Join(img.Tags, ", ")
		}
	case "image inspect":
		var img core.Image
		if err := json.Unmarshal(data, &img); err != nil {
			return m.showText(title, err.Error())
		}
		values = img.Capabilities
		if v := f.input.Value(); v != "" && json.Unmarshal([]byte(v), &grants) != nil {
			return m.showText(title, "Expected a JSON array of capabilities")
		}
	}
	if field.Key == "permission_mode" {
		title += " · " + f.values["harness"]
		details = codexPermissions
		values = append([]string{""}, values...)
	}
	var items []choice
	for _, v := range values {
		label, detail := cmp.Or(v, "Native default"), details[v]
		if field.Key == "image" {
			label, detail = detail, v
		}
		if field.Key == "capabilities" {
			detail = "Add grant"
			if slices.Contains(grants, v) {
				detail = "Remove grant"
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
			f.input.SetValue(v)
			m.pages = m.pages[:len(m.pages)-1]
			return f.input.Focus()
		}})
	}
	cmd := m.menu(title, items)
	if i := slices.Index(values, f.input.Value()); i >= 0 {
		m.top().cursor = i
	}
	return cmd
}
