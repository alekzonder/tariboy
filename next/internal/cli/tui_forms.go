package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
)

type commandForm struct {
	key             string
	def             ck.Command
	initial, values map[string]string
	opened          map[string]string
	input           textarea.Model
	displayed       string
	editing         bool
	options         fieldOptions
}

func formArgs(cmd ck.Command, initial, values map[string]string) []string {
	var args []string
	for _, f := range cmd.Fields {
		value := values[f.Key]
		if !f.Required && value == initial[f.Key] {
			continue
		}
		if value == "" && f.Required {
			continue
		}
		args = append(args, "--"+f.Name+"="+value)
	}
	return args
}

func (m *workspace) settings() tea.Cmd {
	s := m.current()
	v := recordOf(s.settings)
	fields := v.fields()
	key := s.kind + " update"
	if s.kind == "agent" {
		fields["name"] = s.id
	} else {
		fields["id"] = s.id
	}
	return m.form(key, fields)
}

func (m *workspace) form(key string, defaults map[string]string) tea.Cmd {
	def := m.commands[key].Definition
	f := &commandForm{key: key, def: def, initial: map[string]string{}, values: map[string]string{}, input: editor()}
	maps.Copy(f.values, defaults)
	if key == "agent update" || key == "thread update" {
		maps.Copy(f.initial, defaults)
	}
	if key == "thread create" {
		f.values["cwd"] = "."
	}
	f.opened = maps.Clone(f.values)
	p := &page{title: key, form: f}
	for p.cursor < len(def.Fields) && defaults[def.Fields[p.cursor].Key] != "" {
		p.cursor++
	}
	if p.cursor == len(def.Fields) {
		p.cursor = 0
		if len(def.Fields) == 0 {
			p.cursor = 1
		}
	}
	m.pages = append(m.pages, p)
	f.input.SetWidth(m.bodyWidth())
	if len(def.Fields) > 0 {
		f.load(p)
		return f.input.Focus()
	}
	return nil
}

func (f *commandForm) changed(p *page) bool {
	for i, field := range f.def.Fields {
		value := f.values[field.Key]
		if i == p.cursor && f.input.Value() != f.displayed {
			value = f.input.Value()
		}
		if value != f.opened[field.Key] {
			return true
		}
	}
	return false
}

func (f *commandForm) load(p *page) {
	f.editing = false
	if p.cursor >= len(f.def.Fields) {
		return
	}
	field := f.def.Fields[p.cursor]
	f.options = f.fieldOptions(field)
	f.input.SetValue(f.values[field.Key])
	// The editor normalizes tabs and line endings. Preserve untouched source text.
	f.displayed = f.input.Value()
}

func (f *commandForm) save(p *page) {
	if value := f.input.Value(); p.cursor < len(f.def.Fields) && value != f.displayed {
		f.values[f.def.Fields[p.cursor].Key] = value
		f.displayed = value
	}
}

func (f *commandForm) move(p *page, i int) {
	f.save(p)
	p.cursor = i
	f.load(p)
}

func (f *commandForm) action() string {
	switch f.key {
	case "agent update", "thread update", "config set":
		return "Save changes"
	case "agent create":
		return "Create agent"
	case "thread create":
		return "Create thread"
	case "mail send", "mail reply", "iteration send", "thread send":
		return "Send"
	}
	if strings.HasSuffix(f.key, " remove") || strings.HasSuffix(f.key, " delete") {
		return "Delete"
	}
	return "Run"
}

func (f *commandForm) label(i int) string {
	switch i {
	case len(f.def.Fields):
		return "Cancel"
	case len(f.def.Fields) + 1:
		return f.action()
	}
	return f.def.Fields[i].Name
}

func (m *workspace) formAction(p *page) tea.Cmd {
	if p.cursor == len(p.form.def.Fields) {
		return m.back()
	}
	return m.submit(p)
}

func (m *workspace) formSearch(p *page) tea.Cmd {
	f := p.form
	items := make([]choice, len(f.def.Fields)+2)
	for i := range items {
		items[i] = choice{label: f.label(i), run: func() tea.Cmd { f.move(p, i); return nil }}
	}
	return m.searchPage(p, items)
}

func (m *workspace) formKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	f := p.form
	n := len(f.def.Fields)
	key := k.String()
	if key == "ctrl+s" || key == "super+s" {
		return m.submit(p)
	}
	if f.editing {
		if key == "enter" {
			f.save(p)
			f.editing = false
			return nil
		}
		if (key == "up" || key == "down") && strings.Contains(f.input.Value(), "\n") {
			return m.edit(k)
		}
		if key != "up" && key != "down" && key != "f7" && key != "ctrl+n" {
			return m.edit(k)
		}
	}
	switch key {
	case "/":
		return m.formSearch(p)
	case "up":
		f.move(p, (p.cursor+n+1)%(n+2))
	case "down":
		f.move(p, (p.cursor+1)%(n+2))
	case "home":
		f.move(p, 0)
	case "end":
		f.move(p, n+1)
	default:
		if p.cursor >= n {
			if key == "enter" {
				return m.formAction(p)
			}
			return nil
		}
		return m.fieldKey(p, k)
	}
	m.notice = ""
	return nil
}

func (m *workspace) fieldKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	f := p.form
	choices := f.options.values
	switch k.String() {
	case "ctrl+n":
		if len(choices) == 0 {
			return m.pickSetting(p)
		}
		f.input.SetValue(choices[(slices.Index(choices, f.input.Value())+1)%len(choices)])
		return nil
	case "f7":
		return m.pickSetting(p)
	case "enter":
		if len(choices) > 0 || f.options.command != "" {
			return m.pickSetting(p)
		}
		f.editing = true
		return f.input.Focus()
	}
	f.editing = true
	return m.edit(k)
}

func (f *commandForm) line(p *page, i, w int) string {
	if i >= len(f.def.Fields) {
		return short("  [ "+f.label(i)+" ]", w)
	}
	field := f.def.Fields[i]
	label := field.Name
	if field.Required {
		label += " *"
	}
	value := f.values[field.Key]
	if i == p.cursor {
		value = f.input.Value()
	}
	if len(field.Enum) > 0 || field.Type == "bool" || i == p.cursor && (len(f.options.values) > 0 || f.options.command != "") {
		label += " ▾"
	}
	return short(fmt.Sprintf(" %-21s %s", label, value), w)
}

func (m *workspace) formView(p *page) string {
	f := p.form
	w := m.bodyWidth()
	var b strings.Builder
	count := max(1, m.height-13)
	start := max(0, p.cursor-count+1)
	for i := start; i < min(start+count, len(f.def.Fields)+2); i++ {
		line := f.line(p, i, w)
		if i == p.cursor && !p.side {
			line = highlight.Width(w).Render(line)
		}
		fmt.Fprintln(&b, line)
	}
	if p.cursor >= len(f.def.Fields) {
		return b.String() + "\n" + short(f.def.Summary, w) + "\n" + short(f.def.Description, w) + "\n\n" + mint.Render(short("Enter · "+f.label(p.cursor), w))
	}
	help := f.options.hint()
	detail := f.def.Description
	if len(f.options.values) > 0 {
		detail = f.options.help
	}
	if f.def.Fields[p.cursor].Key == "permission_mode" && f.values["harness"] == "codex" {
		if warning := codexPermissions[f.input.Value()]; warning != "" {
			detail = warning
		}
	}
	fmt.Fprintf(&b, "\n%s\n%s\n%s", muted.Render(short(help, w)), f.input.View(), muted.Render(short(detail, w)))
	return b.String()
}

func (m *workspace) submit(p *page) tea.Cmd {
	f := p.form
	if len(f.def.Fields) > 0 {
		f.save(p)
	}
	args := formArgs(f.def, f.initial, f.values)
	params, err := f.def.Parse(args)
	if err == nil {
		err = validateArgs(f.key, params)
	}
	if err != nil {
		m.notice = err.Error()
		return nil
	}
	if m.busy {
		return nil
	}
	m.busy = true
	m.notice = "Running " + f.key + "…"
	p.locked = f.key == "auth root-token reset" || f.key == "auth init" || f.key == "token create"
	if f.def.Model == "stream" || params["follow"] == true && f.key == "daemon logs" {
		return m.terminal(f.key, args)
	}
	if f.key == "login" || f.key == "password change" || f.key == "user create" || f.key == "user reset-password" || f.key == "module install" {
		return m.terminal(f.key, args)
	}
	machine := f.key == "thread create" || f.key == "agent create" || f.key == "thread history" || f.key == "iteration history"
	run := m.runner(f.key, args, machine)
	return func() tea.Msg {
		data, err := run()
		return apply(func() tea.Cmd { return m.finish(p, data, err) })
	}
}

func (m *workspace) finish(p *page, data []byte, err error) tea.Cmd {
	m.busy = false
	key := p.form.key
	if m.top() != p {
		m.notice = key + " completed"
		if err != nil {
			m.notice = key + " failed · check state before retrying"
		}
		return m.refresh()
	}
	p.locked = false
	m.notice = ""
	if err != nil {
		return m.showText(key+" · error", err.Error())
	}
	m.pages = m.pages[:len(m.pages)-1]
	if len(data) == 0 {
		return m.refresh()
	}
	return m.result(key, data)
}

// Keep arguments inside the process, including prompts and JSON bodies.
func (m *workspace) runner(key string, args []string, machine bool) func() ([]byte, error) {
	o, ctx, commands := m.opts, m.ctx, m.commands
	o.command = append(strings.Fields(key), args...)
	o.machine = machine
	o.detach = commands[key].Definition.Model == "operation"
	return func() ([]byte, error) {
		var out, diagnostics bytes.Buffer
		err := o.run(ctx, commands, nil, &out, &diagnostics)
		if err != nil {
			if _, ok := err.(*failure); !ok {
				err = execution(options{}, err)
			}
			return nil, err
		}
		return out.Bytes(), nil
	}
}

func (m *workspace) terminal(key string, args []string) tea.Cmd {
	p := m.top()
	bin, err := os.Executable()
	if err != nil {
		m.busy = false
		m.notice = "CLI executable unavailable"
		return nil
	}
	argv := append([]string{}, m.opts.config...)
	if m.opts.target != "" {
		argv = append(argv, "--context", m.opts.target)
	}
	argv = append(argv, strings.Fields(key)...)
	cmd := exec.CommandContext(m.ctx, bin, append(argv, args...)...)
	var out bytes.Buffer
	if m.commands[key].Definition.Model != "stream" && key != "daemon logs" {
		cmd.Stdout = &out
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			err = fmt.Errorf("%s stopped · check state before retrying: %w", key, err)
		}
		return apply(func() tea.Cmd { return m.finish(p, out.Bytes(), err) })
	})
}

func (m *workspace) result(key string, data []byte) tea.Cmd {
	switch key {
	case "thread create", "agent create":
		var created struct{ ID, Name string }
		if json.Unmarshal(data, &created) == nil {
			t := target{"thread", created.ID}
			if key == "agent create" {
				t = target{"agent", created.Name}
			}
			if t.id != "" {
				m.filter = ""
				return tea.Batch(m.open(t), m.refresh())
			}
		}
	case "iteration history", "thread history":
		var h core.IterationHistory
		if key == "iteration history" {
			_ = json.Unmarshal(data, &h)
		} else {
			_ = json.Unmarshal(data, &h.Events)
		}
		var l timeline
		l.appendEvents(h.Events)
		var b strings.Builder
		if h.Scope != "" {
			fmt.Fprintln(&b, "Scope · "+h.Scope)
		}
		for _, e := range l {
			b.WriteString(eventLine(e, true, m.bodyWidth()))
		}
		if len(l) == 0 {
			b.WriteString("No history")
		}
		m.showText(key, "")
		m.top().text.SetContent(b.String())
		return nil
	case "agent update", "thread update", "thread respond", "thread cancel", "iteration cancel", "agent start", "agent stop", "iteration start":
		m.pages = nil
		m.notice = key + " accepted"
		return m.refresh()
	}
	m.showText(key, string(data))
	return m.refresh()
}
