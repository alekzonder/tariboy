package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/output"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

type commandForm struct {
	key             string
	def             ck.Command
	fields          []ck.Field
	expanded        map[string]bool
	problem         string
	initial, values map[string]string
	opened          map[string]string
	imageLabels     map[string]string
	installed       map[string]bool
	input           textarea.Model
	displayed       string
	editing         bool
	options         fieldOptions
	thread          *threadChoices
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

const startingDraft = "Session starting · Draft kept · Press Enter when ready"
const waitForIdle = "Wait for the current turn to finish before changing settings"

// Drafts and settings can stay open while a session starts or unloads.
func (m *workspace) syncThreadState() {
	if th, ok := m.current().settings.(core.Thread); ok {
		if m.notice == startingDraft && th.Status != "starting" {
			m.notice = ""
		}
		for _, page := range m.pages {
			if f := page.form; f != nil && f.key == "thread update" && f.initial["id"] == th.ID {
				f.initial["run_id"], f.initial["session_id"], f.initial["status"] = th.RunID, th.SessionID, th.Status
				if f.problem == waitForIdle && (th.RunID == "" || th.Status == "ready") {
					f.problem = ""
				}
			}
		}
	}
}

func (f *commandForm) needsUnload(params map[string]any) bool {
	if f.key == "thread update" && f.initial["run_id"] != "" {
		for key := range params {
			if key != "id" && key != "title" {
				return true
			}
		}
	}
	return false
}

func (m *workspace) settings() tea.Cmd {
	s := m.current()
	if th, ok := s.settings.(core.Thread); ok && th.ArchivedAt != "" {
		return m.actions()
	}
	if th, ok := s.settings.(core.Thread); ok && th.Agent != "" {
		m.notice = "Open " + th.Agent + " to change agent settings"
		return nil
	}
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
	if key == "thread create" && defaults["cwd"] == "" {
		f.values["cwd"] = "."
	}
	p := &page{title: key, form: f}
	if key == "iteration send-keys" || key == "thread send-keys" {
		p.title = actionLabels[key]
		if id := defaults["id"]; id != "" {
			target := id
			if key == "thread send-keys" {
				target = m.threadTarget(id)
			} else if m.selected.kind == "agent" && m.iteration.ID == id {
				target = m.current().title + " · " + shortID(id, 8)
			}
			p.title = target + " · " + p.title
			def.Fields = slices.DeleteFunc(slices.Clone(def.Fields), func(field ck.Field) bool {
				return field.Key != "items" && defaults[field.Key] != ""
			})
			f.def = def
		}
	}
	f.fields = def.Fields
	if f.grouped() {
		p.title = map[string]string{
			"thread create": "New thread", "agent create": "New agent",
			"thread update": "Thread settings", "agent update": "Agent settings",
		}[key]
		f.configureSettings()
		if id := f.initial["id"]; id != "" {
			p.title += " · " + m.threadTarget(id)
		} else if name := f.initial["name"]; name != "" {
			p.title += " · " + name
		}
		def = f.def
	}
	f.opened = maps.Clone(f.values)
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
		if f.initial["name"] != "" || f.initial["id"] != "" {
			f.focusField(p, "model")
		} else {
			f.load(p)
		}
		if f.destructive() && defaults[def.Fields[0].Key] != "" {
			return m.formActionConfirm(p, true)
		}
		if key == "thread create" {
			return tea.Batch(f.input.Focus(), m.restoreThreadChoices(p, defaults))
		}
		return f.input.Focus()
	}
	return nil
}

func (f *commandForm) configureSettings() {
	if f.key == "agent update" && f.initial["name"] != "" && f.initial["execution_mode"] == "" {
		config := core.AgentConfig{Interactive: f.initial["interactive"] == "true"}
		config.SetDefaults()
		f.values["execution_mode"], f.initial["execution_mode"] = config.ExecutionMode, config.ExecutionMode
	}
	// Keep the catalog intact for validation and submission of the fixed target.
	fields := slices.DeleteFunc(slices.Clone(f.def.Fields), func(field ck.Field) bool {
		return field.Required && f.initial[field.Key] != "" || field.Key == "interactive"
	})
	groups := []string{"Basics", "Model", "Run", "Access", "Advanced"}
	slices.SortStableFunc(fields, func(a, b ck.Field) int {
		return slices.Index(groups, fieldGroup(a.Key)) - slices.Index(groups, fieldGroup(b.Key))
	})
	f.fields = fields
	f.expanded = map[string]bool{}
	f.rebuildRows()
}

func (m *workspace) threadTarget(id string) string {
	for _, row := range m.sessions {
		if row.kind == "thread" && row.id == id && row.title != "" {
			title := strings.TrimSuffix(row.title, " · "+shortID(id, 6))
			return short(title, max(10, m.bodyWidth()-30)) + " · " + shortID(id, 8)
		}
	}
	return id
}

// Group headings have no key and never enter the command catalog.
func (f *commandForm) rebuildRows() {
	f.def.Fields = nil
	group := "Basics"
	for _, field := range f.fields {
		if next := fieldGroup(field.Key); group != next {
			group = next
			f.def.Fields = append(f.def.Fields, ck.Field{Name: group})
		}
		if group == "Basics" || f.expanded[group] {
			f.def.Fields = append(f.def.Fields, field)
		}
	}
}

func (f *commandForm) focusField(p *page, key string) {
	f.save(p)
	if group := fieldGroup(key); f.grouped() && group != "Basics" && !f.expanded[group] {
		f.expanded[group] = true
		f.rebuildRows()
	}
	for i, field := range f.def.Fields {
		if field.Key == key {
			p.cursor = i
			f.load(p)
			return
		}
	}
}

func (f *commandForm) toggleGroup(p *page) {
	group := f.def.Fields[p.cursor].Name
	f.expanded[group] = !f.expanded[group]
	f.rebuildRows()
	f.load(p)
}

func (f *commandForm) value(p *page, key string) string {
	if p.cursor < len(f.def.Fields) && f.def.Fields[p.cursor].Key == key && f.input.Value() != f.displayed {
		return f.input.Value()
	}
	return f.values[key]
}

func (f *commandForm) changes(p *page) int {
	count := 0
	for _, field := range f.fields {
		if f.value(p, field.Key) != f.opened[field.Key] {
			count++
		}
	}
	return count
}

func (f *commandForm) changed(p *page) bool { return f.changes(p) > 0 }

func (f *commandForm) load(p *page) {
	f.editing = false
	f.problem = ""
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
	if value := f.input.Value(); p.cursor < len(f.def.Fields) && f.def.Fields[p.cursor].Key != "" && value != f.displayed {
		key := f.def.Fields[p.cursor].Key
		if key == "image" && f.key == "agent update" {
			// A replacement image grants everything unless the patch sends an explicit subset.
			before := f.initial["capabilities"]
			f.initial["capabilities"] = ""
			if value == f.initial["image"] {
				f.initial["capabilities"] = f.opened["capabilities"]
			}
			if f.values["capabilities"] == before {
				f.values["capabilities"] = f.initial["capabilities"]
			}
		}
		if key == "harness" && f.thread != nil {
			f.thread.switched = true
			f.thread.check = nil
			f.thread.required = false
			for _, k := range []string{"model", "effort", "permission_mode"} {
				delete(f.values, k)
			}
		}
		f.values[key] = value
		f.displayed = value
		f.rememberThreadChoice(key, value)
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
	case "agent session reset":
		return "Reset"
	case "agent create":
		return "Create agent"
	case "thread create":
		return "Create thread"
	case "iteration send-keys", "thread send-keys":
		return "Send keys"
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
	return f.fieldLabel(f.def.Fields[i])
}

func (f *commandForm) fieldLabel(field ck.Field) string {
	if f.key == "iteration send-keys" || f.key == "thread send-keys" {
		if field.Key == "items" {
			return "Text or keys"
		}
		if field.Key == "run_id" {
			return "Run ID"
		}
		if f.key == "iteration send-keys" {
			return "Iteration ID"
		}
		return "Thread ID"
	}
	if f.grouped() {
		return cmp.Or(settingLabels[field.Key], field.Name)
	}
	return field.Name
}

func (m *workspace) formAction(p *page) tea.Cmd {
	if p.cursor == len(p.form.def.Fields) {
		return m.back()
	}
	if p.form.destructive() {
		return m.formActionConfirm(p, false)
	}
	return m.submit(p)
}

func (f *commandForm) destructive() bool {
	return f.key == "agent remove" || f.key == "thread remove" || f.key == "agent session reset"
}

func (m *workspace) formActionConfirm(p *page, direct bool) tea.Cmd {
	f := p.form
	target := cmp.Or(f.values["name"], f.values["id"])
	if target == "" {
		m.notice = "Enter a target first"
		return nil
	}
	warning := f.def.Summary
	switch f.key {
	case "agent remove":
		warning = "Lose data, iterations, logs, usage and mail access."
	case "thread remove":
		target = m.threadTarget(target)
		warning = "Remove thread. Project and harness files stay."
	case "agent session reset":
		warning = "Forget session and disable automatic runs."
	}
	return m.confirmForm(actionLabels[f.key]+" · "+target, f.action(), warning, direct, func() tea.Cmd { return m.submit(p) })
}

func (m *workspace) confirmForm(title, action, warning string, direct bool, run apply) tea.Cmd {
	m.notice = ""
	actionTitle, target, _ := strings.Cut(title, " · ")
	m.showText(actionTitle, target+"\n"+warning)
	p := m.top()
	p.items = []choice{
		{"Cancel", "Keep current settings", func() tea.Cmd {
			m.pages = m.pages[:len(m.pages)-1]
			if direct {
				return m.back()
			}
			return nil
		}},
		{action, warning, func() tea.Cmd {
			m.pages = m.pages[:len(m.pages)-1]
			return run()
		}},
	}
	p.text.SetHeight(m.reviewHeight(p))
	p.confirm = true
	return nil
}

func (m *workspace) formSearch(p *page) tea.Cmd {
	f := p.form
	items := make([]choice, 0, len(f.fields)+2)
	aliases := map[string]string{}
	for _, field := range f.fields {
		label := f.fieldLabel(field)
		aliases[label] = strings.ReplaceAll(field.Key, "_", "-") + " " + field.Name
		items = append(items, choice{label: label, run: func() tea.Cmd { f.focusField(p, field.Key); return nil }})
	}
	for i := len(f.def.Fields); i < len(f.def.Fields)+2; i++ {
		items = append(items, choice{label: f.label(i), run: func() tea.Cmd { f.move(p, i); return nil }})
	}
	m.searchPage(p, items)
	m.top().aliases = aliases
	return nil
}

func (m *workspace) formKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	f := p.form
	n := len(f.def.Fields)
	key := k.String()
	if key == "ctrl+s" || key == "super+s" {
		if f.destructive() {
			m.notice = "Select " + f.action() + " and press Enter"
			return nil
		}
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
	if f.def.Fields[p.cursor].Key == "" {
		if k.String() == "enter" {
			f.toggleGroup(p)
		}
		return nil
	}
	f.problem = ""
	choices := f.options.values
	switch k.String() {
	case "ctrl+n":
		if len(choices) == 0 {
			return m.pickSetting(p)
		}
		i := slices.Index(choices, f.selectedValue(f.def.Fields[p.cursor]))
		f.chooseValue(p, choices[(i+1)%len(choices)])
		return nil
	case "f7":
		return m.pickSetting(p)
	case "enter":
		if f.options.picker() {
			return m.pickSetting(p)
		}
	}
	if f.fixed(p) {
		if f.options.picker() {
			f.problem = "Enter to choose"
		}
		return nil
	}
	f.editing = true
	if k.String() == "enter" {
		return f.input.Focus()
	}
	return m.edit(k)
}

func (f *commandForm) grouped() bool {
	return f.key == "agent create" || f.key == "agent update" || f.key == "thread create" || f.key == "thread update"
}

func fieldGroup(key string) string {
	switch key {
	case "model", "effort", "prompt":
		return "Model"
	case "execution_mode", "session_policy", "interval_seconds", "timeout_seconds":
		return "Run"
	case "permission_mode", "capabilities":
		return "Access"
	case "harness_options", "environment":
		return "Advanced"
	}
	return "Basics"
}

func keyPreview(value string) string {
	var items []harnesskit.KeyItem
	if json.Unmarshal([]byte(value), &items) != nil || len(items) == 0 {
		return value
	}
	var parts []string
	for _, item := range items {
		if (item.Text == "") == (item.Key == "") {
			return value
		}
		if item.Key != "" {
			parts = append(parts, "["+item.Key+"]")
		} else {
			parts = append(parts, strconv.Quote(item.Text))
		}
	}
	return strings.Join(parts, " ")
}

func (f *commandForm) preview(key, value string) string {
	switch key {
	case "items":
		if strings.HasSuffix(f.key, " send-keys") {
			return keyPreview(value)
		}
	case "cwd":
		if value == "" && f.key == "agent create" {
			return "Agent workspace"
		}
		if value != "" && strings.HasPrefix(f.key, "thread ") {
			if path, err := filepath.Abs(value); err == nil {
				return path
			}
		}
	case "image":
		name, digest, _ := strings.Cut(value, "@sha256:")
		if value == f.initial["image"] {
			digest = cmp.Or(digest, f.initial["digest"])
		}
		if digest != "" {
			return cmp.Or(f.imageLabels[value], name) + " · " + digest[:min(8, len(digest))]
		}
	case "interval_seconds", "timeout_seconds":
		if value != "" {
			return value + " s"
		}
	case "permission_mode":
		return permissionPreview(value)
	case "model", "effort":
		if value == "" {
			return "Native default"
		}
	case "execution_mode", "session_policy":
		if v := f.defaultMode(key); value == "" && v != "" {
			return modeLabels[v] + " (default)"
		}
		return f.modeLabel(value)
	case "capabilities":
		if f.allGrants(value) {
			return "All image grants"
		}
		if value == "" {
			return "None"
		}
		var grants []string
		if json.Unmarshal([]byte(value), &grants) == nil {
			return cmp.Or(strings.Join(grants, ", "), "None")
		}
	}
	return value
}

func (f *commandForm) allGrants(value string) bool {
	return value == "" && (f.key == "agent create" || f.values["image"] != f.initial["image"])
}

func permissionPreview(value string) string {
	return cmp.Or(permissions[value].label, value, "Choose a permission mode")
}

func (f *commandForm) groupSummary(p *page, group string) string {
	switch group {
	case "Model":
		return f.preview("model", f.value(p, "model"))
	case "Run":
		return f.preview("execution_mode", f.value(p, "execution_mode"))
	case "Access":
		access := permissionPreview(f.value(p, "permission_mode"))
		if strings.HasPrefix(f.key, "agent ") {
			access += " · " + f.preview("capabilities", f.value(p, "capabilities"))
		}
		return access
	}
	return "Harness options"
}

func (f *commandForm) line(p *page, i, w int) string {
	prefix := "  "
	if i == p.cursor && !p.side {
		prefix = "❯ "
	}
	if i >= len(f.def.Fields) {
		label := f.label(i)
		if label == "Save changes" {
			label += fmt.Sprintf(" · %d changed", f.changes(p))
		}
		return short(prefix+"[ "+label+" ]", w)
	}
	field := f.def.Fields[i]
	if field.Key == "" {
		if f.expanded[field.Name] {
			return short(prefix+"▾ "+field.Name, w)
		}
		return short(prefix+"▸ "+fmt.Sprintf("%-10s %s", field.Name, f.groupSummary(p, field.Name)), w)
	}
	label := f.label(i)
	value := f.value(p, field.Key)
	if value != f.opened[field.Key] {
		prefix += "● "
	} else {
		prefix += "  "
	}
	if field.Required {
		label += " *"
	}
	if len(field.Enum) > 0 || field.Type == "bool" || i == p.cursor && f.options.picker() {
		label += " ▾"
	}
	if i == p.cursor && f.editing {
		value = "…"
	} else {
		value = f.preview(field.Key, value)
	}
	head := fmt.Sprintf("%s%-*s ", prefix, min(18, w/3), label)
	if field.Key == "cwd" {
		value = middle(strings.ReplaceAll(safeText(value), "\n", " "), max(6, w-ansi.StringWidth(head)))
	}
	return short(head+value, w)
}

func (f *commandForm) fieldWarning(field ck.Field, value string) string {
	if f.key == "iteration resize" || f.key == "thread resize" {
		return "Requires an attached terminal"
	}
	if f.key == "iteration attach" || f.key == "thread attach" && f.values["run_id"] != "" {
		return "Ctrl+] detaches and leaves the process running"
	}
	switch field.Key {
	case "harness_options":
		if value != "" && (!json.Valid([]byte(value)) || !strings.HasPrefix(strings.TrimSpace(value), "{")) {
			return "Expected a JSON object · {} clears options"
		}
	case "interval_seconds", "timeout_seconds":
		if n, err := strconv.Atoi(value); value != "" && (err != nil || n < 0) {
			return "Use whole seconds, zero or greater"
		}
	case "cwd", "harness":
		if f.key == "thread update" && f.initial["session_id"] != "" {
			return "Changing this requires a new thread"
		}
	case "permission_mode":
		if permissions[value].detail != "" {
			return permissions[value].detail
		}
	case "session_policy":
		if f.mode() != "session" {
			return "Reuse a thread or start fresh. Each run starts a new process."
		}
		return "Start over or resume the last run"
	}
	if f.key == "thread update" && f.initial["run_id"] != "" && field.Key != "title" && value != f.opened[field.Key] {
		return "Loaded · unload before applying changes"
	}
	return ""
}

// Reserve both actions and the actual hint/editor height. Clicks use the same rows.
func (m *workspace) formLayout(p *page) (rows []int, details string, inline bool) {
	f := p.form
	w, n := m.bodyWidth(), len(f.def.Fields)
	inline = f.editing && p.cursor < n && !strings.Contains(f.input.Value(), "\n") && ansi.StringWidth(f.input.Value())+ansi.StringWidth(f.label(p.cursor))+7 < w
	details = f.formDetails(p, w, inline)
	count := min(n, max(1, m.height-8-strings.Count(details, "\n")))
	start := min(n-count, max(0, p.cursor-count+1))
	for i := range count {
		rows = append(rows, start+i)
	}
	return append(rows, n, n+1), details, inline
}

func (m *workspace) formView(p *page) string {
	f := p.form
	w := m.bodyWidth()
	rows, details, inline := m.formLayout(p)
	var b strings.Builder
	for _, i := range rows {
		line := f.line(p, i, w)
		if i == p.cursor && !p.side {
			if inline {
				head := "❯ " + f.label(i) + " "
				edit, _, _ := strings.Cut(f.input.View(), "\n")
				line = highlight.Render(head) + ansi.Truncate(edit, w-ansi.StringWidth(head), "")
			} else {
				line = highlight.Width(w).Render(line)
			}
		}
		fmt.Fprintln(&b, line)
	}
	return b.String() + details
}

func (f *commandForm) formDetails(p *page, w int, inline bool) string {
	var b strings.Builder
	n := len(f.def.Fields)
	if p.cursor >= n {
		if f.grouped() {
			return "\n" + mint.Render(short("Enter · "+f.label(p.cursor), w))
		}
		return "\n" + short(f.def.Summary, w) + "\n" + short(f.def.Description, w) + "\n\n" + mint.Render(short("Enter · "+f.label(p.cursor), w))
	}
	field := f.def.Fields[p.cursor]
	if field.Key == "" {
		hint := "Enter to expand"
		if f.expanded[field.Name] {
			hint = "Enter to collapse"
		}
		return "\n" + mint.Render(short(hint+" · "+field.Name, w))
	}
	position := slices.IndexFunc(f.fields, func(other ck.Field) bool { return field.Key == other.Key })
	fmt.Fprintln(&b, mint.Render(short(fmt.Sprintf("%d/%d · %s · %d changed", position+1, len(f.fields), fieldGroup(field.Key), f.changes(p)), w)))
	fmt.Fprintln(&b, muted.Render(short(f.options.hint(), w)))
	if warning := cmp.Or(f.problem, f.fieldWarning(field, f.input.Value())); warning != "" {
		fmt.Fprintln(&b, amber.Render(short(warning, w)))
	}
	if f.editing && !inline {
		b.WriteString(f.input.View())
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (m *workspace) validationError(p *page, err error) {
	f := p.form
	message := err.Error()
	words := strings.Fields(message)
	for _, field := range f.fields {
		if !slices.Contains(words, "--"+field.Name) && !slices.Contains(words, "<"+field.Name+">") {
			continue
		}
		f.focusField(p, field.Key)
		switch {
		case field.Required && f.input.Value() == "":
			f.problem = f.fieldLabel(field) + " is required"
		case field.Key == "timeout_seconds" || field.Key == "interval_seconds":
			f.problem = "Use whole seconds, zero or greater"
		case field.Repeatable:
			f.problem = "Enter a JSON array"
		case field.Type == "object":
			f.problem = "Enter a JSON object"
		case len(field.Enum) > 0:
			f.problem = "Choose one of " + strings.Join(field.Enum, ", ")
		default:
			f.problem = strings.ReplaceAll(message, "--"+field.Name, f.fieldLabel(field))
		}
		return
	}
	m.notice = message
}

func (m *workspace) submit(p *page) tea.Cmd {
	f := p.form
	if len(f.def.Fields) > 0 {
		f.save(p)
	}
	def := m.commands[f.key].Definition
	values := f.values
	if text := values["items"]; strings.HasSuffix(f.key, " send-keys") && text != "" && !strings.HasPrefix(strings.TrimSpace(text), "[") {
		data, _ := json.Marshal([]map[string]string{{"text": text}})
		values = maps.Clone(values)
		values["items"] = string(data)
	}
	args := formArgs(def, f.initial, values)
	params, err := def.Parse(args)
	if err == nil {
		err = prepareArgs(f.key, params)
	}
	if err == nil && !f.validSettings(p) {
		return nil
	}
	if err == nil && f.key == "thread update" && f.initial["session_id"] != "" && (params["cwd"] != nil || params["harness"] != nil) {
		return m.confirmForm("New thread required · "+m.threadTarget(f.values["id"]), "Create with these settings", "Review a new thread. The original will stay unchanged.", false, func() tea.Cmd {
			defaults := map[string]string{}
			for _, field := range m.commands["thread create"].Definition.Fields {
				defaults[field.Key] = values[field.Key]
			}
			return m.form("thread create", defaults)
		})
	}
	for _, key := range []string{"interval_seconds", "timeout_seconds"} {
		if n, ok := params[key].(int); ok && n < 0 {
			err = fmt.Errorf("--%s must be nonnegative", strings.ReplaceAll(key, "_", "-"))
		}
	}
	if err != nil {
		m.validationError(p, err)
		return nil
	}
	if m.busy {
		return nil
	}
	if f.needsUnload(params) {
		if status := f.initial["status"]; status != "" && status != "ready" {
			f.problem = waitForIdle
			return nil
		}
		return m.confirmForm("Loaded thread · "+m.threadTarget(f.values["id"]), "Unload and apply", "Stop the idle session before updating settings.", false, func() tea.Cmd { return m.executeForm(p, args, params, true) })
	}
	return m.executeForm(p, args, params, false)
}

func (m *workspace) executeForm(p *page, args []string, params map[string]any, unload bool) tea.Cmd {
	f := p.form
	m.busy = true
	m.notice = "Running " + f.key + "…"
	p.locked = f.key == "agent remove" || f.key == "thread remove" || f.key == "auth root-token reset" || f.key == "auth init" || f.key == "token create"
	if f.def.Model == "stream" || params["follow"] == true && f.key == "daemon logs" {
		return m.terminal(f.key, args)
	}
	if f.key == "login" || f.key == "password change" || f.key == "user create" || f.key == "user reset-password" || f.key == "module install" {
		return m.terminal(f.key, args)
	}
	run := m.runner(f.key, args, machineResult(f.key))
	if unload {
		stop := m.runner("thread unload", []string{"--id=" + f.values["id"]}, false)
		p.locked = true
		update := run
		run = func() ([]byte, error) {
			if _, err := stop(); err != nil {
				return nil, err
			}
			return update()
		}
	}
	if f.key == "thread update" && f.mode() == "session" && (params["model"] != nil || params["effort"] != nil) {
		q := threadQuery{f.values["harness"], f.mode(), f.values["cwd"], f.values["model"]}
		ctx, cfg, effort := m.ctx, m.config, f.values["effort"]
		update := run
		run = func() ([]byte, error) {
			check := threadCheck{query: q}
			check.setFields(q.inspect(ctx, cfg))
			if !check.installed {
				return nil, fmt.Errorf("could not check %s settings on the server", q.name)
			}
			if _, problem := check.problem(effort); problem != "" {
				return nil, fmt.Errorf("%s", problem)
			}
			return update()
		}
	}
	return func() tea.Msg {
		data, err := run()
		return apply(func() tea.Cmd { return m.finish(p, data, err) })
	}
}

func (m *workspace) finish(p *page, data []byte, err error) tea.Cmd {
	m.busy = false
	key := p.form.key
	if err == nil && (key == "thread remove" || key == "agent remove") {
		return m.removed(p)
	}
	if m.top() != p {
		m.notice = key + " completed"
		if err != nil {
			m.notice = key + " failed · check state before retrying"
		}
		return nil
	}
	p.locked = false
	m.notice = ""
	if err != nil {
		return m.showText(key+" · error", err.Error())
	}
	m.pages = m.pages[:len(m.pages)-1]
	if len(data) == 0 && key != "operation logs" {
		return nil
	}
	if p.form.def.Model == "operation" && key != "module install" {
		return m.operationReceipt(key, data)
	}
	return m.result(key, data)
}

func machineResult(key string) bool {
	switch key {
	case "agent update", "agent assign", "mail send", "thread create", "agent create", "thread fork", "thread history", "iteration history", "iteration screen", "iteration logs", "thread screen", "thread logs":
		return true
	}
	return false
}

// Keep arguments inside the process, including prompts and JSON bodies.
func (m *workspace) runner(key string, args []string, machine bool) func() ([]byte, error) {
	o, ctx, commands := m.opts, m.ctx, m.commands
	o.workspace = true
	o.detach = commands[key].Definition.Model == "operation"
	o.machine = machine || o.detach
	width := m.bodyWidth()
	return func() ([]byte, error) {
		out := output.Buffer{Width: width}
		var diagnostics bytes.Buffer
		err := o.runBinding(ctx, commands, key, args, nil, &out, &diagnostics)
		if err != nil {
			if _, ok := err.(*failure); !ok {
				err = execution(options{}, err)
			}
			return nil, err
		}
		return out.Bytes(), nil
	}
}

const terminalProfile = "TARIBOY_TUI_PROFILE"

func (m *workspace) terminal(key string, args []string) tea.Cmd {
	p := m.top()
	var profile string
	if key != "daemon logs" {
		var err error
		profile, err = remote.WorkspaceProfile(m.ctx, m.config)
		if err != nil {
			m.busy = false
			p.locked = false
			return m.showText(key+" · error", execution(options{}, err).Error())
		}
	}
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
	if profile != "" {
		cmd.Env = append(cmd.Environ(), terminalProfile+"="+profile)
	}
	var out bytes.Buffer
	if m.commands[key].Definition.Model != "stream" && key != "daemon logs" {
		cmd.Stdout = &out
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			err = fmt.Errorf("%s stopped · check state before retrying: %w", key, err)
		}
		return apply(func() tea.Cmd {
			return tea.Batch(tea.RequestWindowSize, tea.ClearScreen, m.finish(p, out.Bytes(), err))
		})
	})
}

func (m *workspace) result(key string, data []byte) tea.Cmd {
	switch key {
	case "operation logs":
		return m.showText(key, cmp.Or(string(data), "No log entries yet"))
	case "mail send":
		var rows []json.RawMessage
		if json.Unmarshal(data, &rows) == nil {
			var items []choice
			for _, row := range rows {
				r := recordOf(row).fields()
				items = append(items, choice{"#" + r["id"] + " → " + r["to"] + " · " + r["status"], "Open conversation", func() tea.Cmd {
					return m.records("Conversation", "mail list", map[string]string{"thread": r["thread"]})
				}})
			}
			return m.menu("Mail sent", items)
		}
	case "iteration screen", "iteration logs", "thread screen", "thread logs":
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return m.showText(key+" · error", err.Error())
		}
		return m.showText(key, ansi.Strip(text))
	case "thread create", "thread fork":
		var created core.Thread
		if json.Unmarshal(data, &created) == nil && created.ID != "" {
			row := threadRow(created)
			// The creation reply may precede the list that tells us which output to watch.
			if !slices.ContainsFunc(m.sessions, func(s sessionRow) bool { return s.target == row.target }) {
				m.sessions = append(m.sessions, row)
			}
			m.filter = ""
			return tea.Batch(m.open(row.target), m.refresh())
		}
	case "agent create":
		var created core.Agent
		if json.Unmarshal(data, &created) == nil && created.Name != "" {
			m.filter = ""
			return tea.Batch(m.open(target{"agent", created.Name}), m.refresh())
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
			b.WriteString(conversationLine(e, true, m.bodyWidth(), key == "iteration history"))
		}
		if len(l) == 0 {
			b.WriteString("No history")
		}
		m.showText(key, "")
		m.top().text.SetContent(b.String())
		return nil
	case "agent update", "agent assign":
		m.pages = nil
		var a core.Agent
		_ = json.Unmarshal(data, &a)
		m.notice = "Settings saved · Effective next iteration"
		if reason := sessionHint(a); reason != "" {
			m.notice = "Saved · Next run paused · " + reason
		} else if a.SavedSession != nil {
			m.notice = "Saved for next iteration · Persistent session preserved"
		}
		return nil
	case "thread update", "thread respond", "thread cancel", "thread start", "iteration respond", "iteration cancel", "agent start", "agent stop", "iteration start":
		m.pages = nil
		m.notice = key + " accepted"
		return nil
	}
	m.showText(key, string(data))
	return nil
}
