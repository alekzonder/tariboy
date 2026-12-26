package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	api "github.com/alekzonder/tariboy/next/sdk/go/core"
)

var permissions = map[string]struct{ label, detail string }{
	"default":      {"Default", "Use native sandbox and approval settings"},
	"read-only":    {"Read only", "Prevent changes to files"},
	"ask":          {"Ask for approval", "Ask before restricted actions"},
	"accept-edits": {"Allow edits", "Automatically allow file edits"},
	"auto-review":  {"Automatic review", "Have the harness review approval requests"},
	"deny":         {"Deny restricted actions", "Deny requests for additional permissions"},
	"full-access":  {"Full access", "Full access without normal approval checks"},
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
		if f.key == "thread create" {
			return "session"
		}
		if f.key == "agent create" && f.values["harness"] != "" {
			return harnesskit.DefaultExecutionMode(f.values["harness"])
		}
	case "session_policy":
		return "fresh"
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

func (o fieldOptions) picker() bool {
	return len(o.values) > 0 || o.command != ""
}

func (f *commandForm) fixed(p *page) bool {
	return len(f.options.values) > 0 || f.grouped() && f.def.Fields[p.cursor].Key == "permission_mode"
}

func (f *commandForm) modeLabel(value string) string {
	if value == "persistent" && f.mode() != "session" {
		return "Reuse thread (persistent)"
	}
	return cmp.Or(modeLabels[value], value)
}

func (f *commandForm) mode() string {
	if strings.HasPrefix(f.key, "thread ") {
		return cmp.Or(f.values["execution_mode"], "session")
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
	if strings.HasSuffix(f.key, " send-keys") && field.Key == "items" {
		o.help = "F7 add key · No automatic Enter · Advanced input accepts a JSON array"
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
		if mode != "session" && strings.HasPrefix(f.key, "thread ") {
			o.values = []string{"claude", "codex", "cursor", "opencode", "stub"}
		} else if mode == "session" && (f.key != "agent create" || f.values["execution_mode"] != "") {
			o.values = []string{"claude", "codex", "opencode"}
		}
	case "execution_mode":
		if caps, err := harnesskit.Catalog(name, "exec"); err == nil {
			o.values = caps.Modes
		}
	case "permission_mode", "model", "effort":
		return f.harnessOptions(field, mode, name)
	}
	return o
}

func (f *commandForm) harnessCatalog(name, mode string) (harnesskit.Capabilities, error) {
	return (harnesskit.Config{Harness: name, Mode: mode, Iteration: strings.HasPrefix(f.key, "agent ")}).Catalog()
}

func (f *commandForm) harnessOptions(field ck.Field, mode, name string) fieldOptions {
	caps, err := f.harnessCatalog(name, mode)
	if err != nil {
		return fieldOptions{help: "Choose a compatible harness and execution mode"}
	}
	spec := caps.Fields[field.Key]
	if spec.Support == harnesskit.Unsupported {
		return fieldOptions{help: "Unsupported by " + name + " in " + mode}
	}
	if field.Key == "permission_mode" && f.thread == nil {
		return fieldOptions{help: "Check available permissions on the server", command: "harness inspect", params: map[string]string{
			"name": name, "mode": mode,
		}}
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
	if strings.HasSuffix(p.form.key, " send-keys") && p.form.def.Fields[p.cursor].Key == "items" {
		return m.keyPicker(p.form)
	}
	if o.command == "" {
		if len(o.values) > 0 {
			return m.settingMenu(p, nil)
		}
		return nil
	}
	thread := p.form.thread
	run := m.runner(o.command, formArgs(m.commands[o.command].Definition, nil, o.params), true)
	return m.loadPage(o.command, func() apply {
		data, err := run()
		return func() tea.Cmd {
			if err != nil {
				return m.showText(o.command, err.Error())
			}
			if thread != p.form.thread {
				return m.showText(o.command, "Connection changed. Open the list again.")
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
		if strings.HasPrefix(f.key, "thread ") && f.values[field.Key] != "" && (field.Key == "effort" || field.Key == "model" && !info.RequiresProxyModel) {
			values = append([]string{""}, values...)
		}
		if field.Key == "permission_mode" {
			values = f.permissionChoices(p, info.Capabilities)
		}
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
		if len(images) == 0 {
			return m.menu("No local images", []choice{
				{"Build image", "From a source directory", func() tea.Cmd { return m.startImageForm("image build") }},
				{"Pull image", "From an OCI registry", func() tea.Cmd { return m.startImageForm("image pull") }},
			})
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
	}
	if field.Key == "harness" && f.grouped() {
		for _, name := range values {
			details[name] = "Checking server…"
		}
		m.openSettingChoices(p, title, values, grants, details)
		return m.harnessAvailability(f, m.top(), values)
	}
	return m.openSettingChoices(p, title, values, grants, details)
}

func (f *commandForm) permissionChoices(p *page, info harnesskit.Capabilities) []string {
	caps, _ := f.harnessCatalog(f.values["harness"], f.mode())
	values := slices.DeleteFunc(info.Fields["permission_mode"].Values, func(v string) bool { return !slices.Contains(caps.Fields["permission_mode"].Values, v) })
	if info.Harness != caps.Harness {
		return values
	}
	if f.installed != nil {
		f.installed[info.Harness] = info.Installed
	}
	if c := f.thread; c != nil && c.check != nil && c.check.query.model == f.options.params["model"] && info.Mode == f.mode() {
		// The operator's lookup supersedes an older background check.
		c.check = &threadCheck{query: c.check.query, installed: info.Installed, policies: values, effort: info.Fields["effort"], requiredModel: info.RequiresProxyModel && info.Fields["model"].Default == ""}
		f.applyThreadChoices(p)
	}
	return values
}

func (m *workspace) openSettingChoices(p *page, title string, values, grants []string, details map[string]string) tea.Cmd {
	f := p.form
	field := f.def.Fields[p.cursor]
	selected := f.selectedValue(field)
	thread := f.thread
	var items []choice
	for _, v := range values {
		label, detail := cmp.Or(v, "Native default"), details[v]
		if field.Key == "permission_mode" {
			label, detail = permissions[v].label, permissions[v].detail
			label += " · " + v
		}
		if field.Key == "execution_mode" || field.Key == "session_policy" {
			label, detail = f.modeLabel(v), v
			if v == "persistent" && f.mode() != "session" {
				detail = "Same thread, new process each run"
			}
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
			if f.thread == thread {
				if v != selected || thread != nil && f.editing {
					f.chooseValue(p, v)
				} else if thread != nil {
					f.rememberThreadChoice(field.Key, v)
				}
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
	if !f.editing || f.thread != nil {
		f.editing = false
		f.save(p)
		switch f.def.Fields[p.cursor].Key {
		case "execution_mode":
			f.syncSessionPolicy()
			f.validSettings(p)
		case "harness":
			f.validSettings(p)
		}
	}
}

// Agent patches reset an omitted policy when leaving session mode.
func (f *commandForm) syncSessionPolicy() {
	if f.key != "agent update" || f.opened["execution_mode"] != "session" || f.opened["session_policy"] != "persistent" {
		return
	}
	before := f.initial["session_policy"]
	f.initial["session_policy"] = f.opened["session_policy"]
	if f.mode() != "session" {
		f.initial["session_policy"] = "fresh"
	}
	if f.values["session_policy"] == before {
		f.values["session_policy"] = f.initial["session_policy"]
	}
}

func (f *commandForm) validSettings(p *page) bool {
	if deadline := f.values["deadline"]; f.key == "mail send" && deadline != "" {
		if _, err := time.Parse(time.RFC3339, deadline); err != nil {
			f.focusField(p, "deadline")
			f.problem = "Try 2030-01-03T12:00:00Z"
			return false
		}
	}
	name, permission := f.values["harness"], f.values["permission_mode"]
	if f.thread != nil && !f.validThreadChoices(p) {
		return false
	}
	if !f.grouped() || name == "" {
		return true
	}
	if name == f.initial["harness"] && f.values["execution_mode"] == f.initial["execution_mode"] && permission == f.initial["permission_mode"] {
		return true
	}
	caps, err := f.harnessCatalog(name, f.mode())
	if err != nil {
		f.focusField(p, "harness")
		f.problem = "Choose a harness for " + f.mode()
		return false
	}
	if installed, known := f.installed[name]; known && !installed && permission != "default" {
		f.focusField(p, "permission_mode")
		f.problem = name + " is not installed · Select Default or change harness"
		return false
	}
	subject := harnesskit.Agent
	if strings.HasPrefix(f.key, "thread ") && harnesskit.DescribeMode(f.mode()).Send {
		subject = harnesskit.Thread
	}
	if f.thread != nil {
		caps.Fields["permission_mode"] = harnesskit.Field{Values: f.thread.check.policies}
	}
	if _, err := harnesskit.ResolvePermission(subject, permission, caps); err != nil {
		f.focusField(p, "permission_mode")
		f.problem = "Choose permissions for " + name + " · " + f.mode()
		return false
	}
	return true
}

// The list covers session adapters. Check process-only programs on the same target.
func (m *workspace) harnessAvailability(f *commandForm, menu *page, names []string) tea.Cmd {
	ctx, cfg := m.ctx, m.config
	return func() tea.Msg {
		installed := map[string]bool{}
		if conn, err := remote.Connection(ctx, cfg); err == nil {
			cl := api.NewClient(conn).Core.Harness
			if list, err := cl.List(ctx, api.CoreHarnessListParams{}); err == nil {
				for _, c := range list {
					installed[c.Harness] = c.Installed
				}
			}
			for _, name := range names {
				if harnesskit.DefaultExecutionMode(name) == "exec" {
					if c, err := cl.Inspect(ctx, api.CoreHarnessInspectParams{Name: name, Mode: new("exec")}); err == nil {
						installed[name] = c.Installed
					}
				}
			}
		}
		return apply(func() tea.Cmd {
			i := slices.Index(m.pages, menu)
			if i < 0 {
				return nil
			}
			f.installed = installed
			showAvailability(menu.items, installed)
			// Search copies both the complete set and its current matches.
			if i+1 < len(m.pages) && m.pages[i+1].all != nil {
				search := m.pages[i+1]
				showAvailability(search.all, installed)
				showAvailability(search.items, installed)
			}
			return nil
		})
	}
}

func showAvailability(items []choice, installed map[string]bool) {
	for i := range items {
		ok, known := installed[items[i].label]
		switch {
		case !known:
			items[i].detail = "Unknown"
		case ok:
			items[i].detail = "Installed"
		default:
			items[i].detail = "Not installed"
		}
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
