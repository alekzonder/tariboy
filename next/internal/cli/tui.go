package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/remote"
	"github.com/alekzonder/tariboy/next/internal/config"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"golang.org/x/term"
)

func (o options) runTUI(ctx context.Context, commands remote.Catalog, in io.Reader, out io.Writer) error {
	tty := func(v any) bool { f, ok := v.(*os.File); return ok && term.IsTerminal(int(f.Fd())) }
	if o.machine || !tty(in) || !tty(out) {
		return usage(o, errors.New("tui requires terminal input and output without --json"), commands, "tui")
	}
	c, err := o.loadConfig(false)
	if err != nil {
		return err
	}
	// Pin the original destination even when the operator changes the saved default.
	if c.Context != "@direct" && os.Getenv("TARIBOY_RPC_URL") == "" {
		o.target = c.Context
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for changed := false; ; changed = true {
		session := remote.WithWorkspace(ctx)
		m := newWorkspace(session, o, c, commands)
		if changed {
			m.notice = "Connection profile changed · select the session again"
		}
		_, err = tea.NewProgram(m, tea.WithContext(session), tea.WithInput(in), tea.WithOutput(out)).Run()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(context.Cause(session), remote.ErrProfileChanged) {
			continue
		}
		if err != nil {
			return dk.New("tui.terminal", "Unable to run the interactive terminal").WithCause(err)
		}
		return nil
	}
}

type target struct{ kind, id string }
type choice struct {
	label, detail string
	run           func() tea.Cmd
}
type page struct {
	refreshDetails    func()
	aliases           map[string]string
	actions           bool
	title             string
	items, all, extra []choice
	query             string
	side              bool
	cursor            int
	text              *viewport.Model
	form              *commandForm
	locked            bool
	loading           bool
	confirm, slash    bool
}
type workspace struct {
	clock                 activityClock
	sending               map[target]pendingInput
	collapsed, largeInput bool
	listState
	parent                 listState
	owner                  string
	help                   bool
	chord                  time.Time
	filterHits             map[int]int
	toolFocus              int
	sideHits               map[int]int
	toolHits               map[int]int
	tools                  []toolRow
	toggled                map[toolID]bool
	ctx                    context.Context
	opts                   options
	config                 config.Config
	commands               remote.Catalog
	width, height          int
	sessions               []sessionRow
	selected               target
	cursor                 int
	side, search, expanded bool
	notice                 string
	input                  textarea.Model
	drafts                 map[target]string
	draftTargets           map[target]map[string]string
	feed                   viewport.Model
	events, history        timeline
	historyInfo            string
	older                  historyCursor
	loadingOlder           bool
	historyAt              time.Time
	replayTurn             string
	eventLines, liveLines  []int
	unread                 int
	conversations          map[target]conversation
	cursorRPC              core.ThreadCursor
	iteration              core.Iteration
	iterationPermissions   timeline
	journal, lastPane      string
	epoch                  int
	stop                   context.CancelFunc
	pages                  []*page
	busy                   bool
	listEpoch              int
	stopLists              context.CancelFunc
	threadMemory           *threadPreferences
	threadWrites           threadWrites
	threadEpoch            int
	disconnected           bool
}

func editor() textarea.Model {
	input := textarea.New()
	input.SetPromptFunc(2, func(p textarea.PromptInfo) string {
		if p.LineNumber == 0 && p.Focused {
			return "› "
		}
		return "  "
	})
	input.KeyMap.InsertNewline.SetKeys("enter", "ctrl+j", "alt+enter", "shift+enter")
	input.ShowLineNumbers = false
	input.CharLimit = 0
	input.MaxHeight = 0
	input.MaxWidth = 0
	input.EndOfBufferCharacter = ' '
	input.SetHeight(3)
	return input
}

func newWorkspace(ctx context.Context, o options, c config.Config, commands remote.Catalog) *workspace {
	m := &workspace{sending: map[target]pendingInput{}, ctx: ctx, opts: o, config: c, commands: commands, side: true, input: editor(), feed: viewport.New(), drafts: map[target]string{}, draftTargets: map[target]map[string]string{}, conversations: map[target]conversation{}}

	styles := m.input.Styles()
	styles.Focused.CursorLine = styles.Focused.Text
	styles.Focused.Prompt = styles.Focused.Text
	styles.Focused.Placeholder = styles.Focused.Text
	styles.Blurred.Placeholder = muted
	m.input.SetStyles(styles)
	m.input.DynamicHeight = true
	m.resize(80, 24)
	return m
}

type apply func() tea.Cmd

func (m *workspace) Init() tea.Cmd {
	m.clock.lists = time.Now()
	return tea.Batch(m.refresh(), m.tick())
}
func (m *workspace) top() *page {
	if len(m.pages) > 0 {
		return m.pages[len(m.pages)-1]
	}
	return nil
}

func (m *workspace) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(activityTick); ok {
		m.clock.pending = false
		m.clock.frame++
		return m, m.tick()
	}
	wasBusy := m.busy
	model, cmd := m.update(msg)
	if m.busy && !wasBusy {
		m.clock.action = time.Now()
	}
	return model, tea.Batch(cmd, m.checkThreadChoices(m.top()), m.tick())
}

func (m *workspace) tooSmall() bool { return m.width < 30 || m.height < 14 }

func (m *workspace) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Keep receiving server updates, but never act on an invisible selection.
	if m.tooSmall() {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.PasteMsg:
			return m, nil
		}
	}
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(x.Width, x.Height)
	case tea.KeyPressMsg:
		return m, m.key(x)
	case listUpdate:
		return m, m.receiveLists(x)
	case apply:
		return m, x()
	case streamUpdate:
		return m, m.receive(x)
	case tea.MouseClickMsg:
		if x.Button == tea.MouseLeft {
			return m, m.click(x.X, x.Y)
		}
	case tea.MouseWheelMsg:
		if x.X < m.sideWidth() {
			if m.onSide() {
				switch x.Button {
				case tea.MouseWheelUp:
					m.cursor = max(0, m.cursor-1)
				case tea.MouseWheelDown:
					m.cursor = max(0, min(len(m.filtered())-1, m.cursor+1))
				}
			}
			return m, nil
		}
		if p := m.top(); p != nil {
			if p.text != nil {
				*p.text, _ = p.text.Update(x)
			}
		} else {
			m.feed, _ = m.feed.Update(x)
			if x.Button == tea.MouseWheelUp {
				return m, m.loadOlder()
			}
			if m.feed.AtBottom() {
				m.unread = 0
			}
		}
		return m, nil
	default:
		return m, m.edit(msg)
	}
	return m, nil
}

func (m *workspace) archived() bool {
	t, ok := m.current().settings.(core.Thread)
	return ok && t.ArchivedAt != ""
}

func (m *workspace) edit(msg tea.Msg) tea.Cmd {
	if m.top() == nil && !m.onSide() && m.archived() {
		return nil
	}
	if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "ctrl+v" {
		return m.paste(textarea.Paste)
	}
	if m.onSide() {
		if paste, ok := msg.(tea.PasteMsg); ok && m.search {
			m.filter += strings.TrimSpace(safeText(paste.Content))
			m.cursor = 0
		}
		return nil
	}
	var cmd tea.Cmd
	if p := m.top(); p != nil {
		if paste, ok := msg.(tea.PasteMsg); ok && p.all != nil {
			p.filterItems(p.query + paste.Content)
			return nil
		}
		if p.form != nil && !p.locked && p.cursor < len(p.form.def.Fields) && p.form.def.Fields[p.cursor].Key != "" {
			if p.form.fixed(p) {
				return nil
			}
			if _, ok := msg.(tea.PasteMsg); ok {
				p.form.editing = true
			}
			p.form.input, cmd = p.form.input.Update(msg)
		}
	} else if !m.side {
		empty := m.input.Value() == ""
		m.input, cmd = m.input.Update(msg)
		if m.input.Value() == "" {
			delete(m.draftTargets, m.selected)
		} else if empty {
			_, m.draftTargets[m.selected] = m.destination()
		}
		m.sizeEditor()
	}
	return cmd
}

func (m *workspace) paste(read tea.Cmd) tea.Cmd {
	epoch, p := m.epoch, m.top()
	field := 0
	if p != nil {
		field = p.cursor
	}
	return func() tea.Msg {
		msg := read()
		return apply(func() tea.Cmd {
			if m.tooSmall() || m.epoch != epoch || m.top() != p || p != nil && p.cursor != field {
				return nil
			}
			return m.edit(msg)
		})
	}
}

func (m *workspace) focus(side bool) tea.Cmd {
	m.side = side || m.selected.id == ""
	if !m.side && m.tab != 0 && !m.keepOpen {
		m.keepOpen = true
		m.pointAt(m.selected)
	}
	if m.side && m.toolFocus > 0 {
		m.toolFocus = 0
		m.renderFeed()
	}
	if m.side || m.toolFocus > 0 {
		m.input.Blur()
		return nil
	}
	return m.input.Focus()
}

func (m *workspace) key(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if p := m.top(); p != nil && p.locked {
		m.notice = "Waiting for command to finish…"
		return nil
	}
	if p := m.top(); p != nil && p.confirm {
		return m.confirmKey(p, k)
	}
	if !m.busy && !strings.HasPrefix(m.notice, "Sessions disconnected") {
		m.notice = ""
	}
	if m.top() == nil {
		if cmd, ok := m.workspaceShortcut(k); ok {
			return cmd
		}
	}
	if key == "ctrl+c" {
		return m.leave(m.pages, m.quit)
	}
	if key == "tab" || key == "shift+tab" {
		if m.top() != nil {
			return m.switchPane()
		}
		if m.onSide() {
			m.search = false
			return m.sideKey(k)
		}
		return m.center()
	}
	if p := m.top(); p != nil && !p.side {
		if key == "esc" {
			m.notice = ""
			if p.slash {
				m.input.SetValue("/" + p.query)
				m.sizeEditor()
			}
			if p.form != nil && p.form.editing {
				p.form.load(p)
				return nil
			}
			return m.back()
		}
		return m.pageKey(p, k)
	}
	if key == "esc" {
		return m.escape()
	}
	if m.search && m.onSide() {
		return m.searchKey(k)
	}
	return m.workspaceKey(k)
}

func (m *workspace) workspaceKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if !m.onSide() && scrollHistory(&m.feed, key) {
		return m.afterScroll(key)
	}
	if !m.onSide() {
		if key == "alt+up" || key == "alt+down" {
			return m.pickTool(key == "alt+up")
		}
		if m.toolFocus > 0 {
			switch key {
			case "enter":
				m.toggleTool(m.toolFocus - 1)
				return nil
			case "alt+d":
				return m.toolDiagnostics()
			case "ctrl+t", "f5":
			default:
				m.leaveTool()
			}
		}
	}
	switch key {
	case "ctrl+k":
		return m.sections()
	case "f1":
		return m.showText("Keyboard", tuiHelp)
	case "f2":
		return m.focusedAction(false)
	case "f3":
		return m.form("thread create", nil)
	case "f4":
		return m.form("agent create", nil)
	case "f5":
		if m.top() == nil && m.selected.id != "" {
			side := m.side
			cmd := m.open(m.selected)
			m.focus(side)
			return tea.Batch(cmd, m.refresh())
		}
		return m.refresh()
	case "f6":
		return m.focusedAction(true)
	case "ctrl+t":
		m.expanded = !m.expanded
		clear(m.toggled)
		m.renderFeed()
	default:
		if m.onSide() {
			return m.sideKey(k)
		}
		return m.composerKey(k)
	}
	return nil
}

func (m *workspace) composerKey(k tea.KeyPressMsg) tea.Cmd {
	if m.archived() {
		if k.String() == "left" {
			return m.center()
		}
		return nil
	}
	key := k.String()
	if key == "f8" {
		m.largeInput = !m.largeInput
		m.resize(m.width, m.height)
		return nil
	}
	if m.input.Value() == "" {
		switch key {
		case "left":
			return m.center()
		case "/":
			return m.commandsMenu()
		}
	}
	if key == "enter" {
		return m.send()
	}
	return m.edit(k)
}

func (m *workspace) searchKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "enter":
		m.search = false
		if len(m.filtered()) > 0 {
			return m.sideKey(k)
		}
	case "down":
		m.search = false
	case "backspace":
		m.filter = deleteRune(m.filter)
	default:
		m.filter += k.Text
	}
	m.cursor = 0
	return nil
}

func (m *workspace) pageKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	if p.form != nil {
		if k.String() == "f1" {
			return m.showText("Keyboard", formHelp)
		}
		return m.formKey(p, k)
	}
	if p.text != nil {
		if k.String() == "?" && p.text.GetContent() == centerHelp {
			return m.back()
		}
		if len(p.items) > 0 {
			if !scrollHistory(p.text, k.String()) && k.String() != "/" {
				return m.menuKey(p, k)
			}
			return nil
		}
		if !scrollHistory(p.text, k.String()) {
			*p.text, _ = p.text.Update(k)
		}
		return nil
	}
	return m.menuKey(p, k)
}

func (m *workspace) menu(title string, items []choice) tea.Cmd {
	if len(items) == 0 {
		return m.showText(title, "No results")
	}
	m.pages = append(m.pages, &page{title: title, items: items})
	return nil
}

func (m *workspace) showText(title, text string) tea.Cmd {
	v := viewport.New(viewport.WithWidth(m.bodyWidth()), viewport.WithHeight(m.height-7))
	v.SoftWrap = true
	v.SetContent(safeText(text))
	m.pages = append(m.pages, &page{title: title, text: &v})
	return nil
}

func (m *workspace) click(x, y int) tea.Cmd {
	if p := m.top(); p != nil {
		if p.locked || p.confirm && x < m.sideWidth() {
			return nil
		}
		if p.side != (x < m.sideWidth()) {
			m.switchPane()
		}
		if !p.side {
			if p.slash {
				if i := y - m.suggestionStart(len(p.items)); i >= 0 && i < len(p.items) {
					return m.choose(p, i)
				}
				return nil
			}
			return m.pageClick(p, y-m.pageOffset(p))
		}
	}
	if x < m.sideWidth() {
		return m.centerClick(x, y)
	}
	if m.help {
		m.help = false
		return nil
	}
	if y == feedTop+m.feed.Height() {
		if len(m.pending(m.current()).requests) > 0 {
			m.focus(false)
			return m.actions()
		}
	}
	if y >= feedTop && y < feedTop+m.feed.Height() {
		if i, ok := m.toolHits[m.feed.YOffset()+y-feedTop]; ok {
			m.toggleTool(i)
		}
		return nil
	}
	return m.focus(false)
}

func (m *workspace) pageClick(p *page, y int) tea.Cmd {
	if p.text != nil && len(p.items) > 0 {
		if i := y - 4 - p.text.Height(); i >= 0 && i < len(p.items) {
			return m.choose(p, i)
		}
		return nil
	}
	if y < 3 || y >= m.height-3 || p.text != nil {
		return nil
	}
	if p.form != nil {
		rows, _, _ := m.formLayout(p)
		if y-3 < len(rows) {
			i := rows[y-3]
			p.form.move(p, i)
			if i >= len(p.form.def.Fields) {
				return m.formAction(p)
			}
			if p.form.def.Fields[i].Key == "" {
				p.form.toggleGroup(p)
			} else if p.form.options.picker() {
				return m.pickSetting(p)
			}
		}
		return nil
	}
	count, step := m.menuLayout(p)
	i := max(0, p.cursor-count+1) + (y-3)/step
	if (y-3)/step < count && i < len(p.items) {
		return m.choose(p, i)
	}
	return nil
}

func (m *workspace) confirmKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if p.text != nil && scrollHistory(p.text, key) {
		return nil
	}
	switch key {
	case "esc":
		return m.choose(p, 0)
	case "up", "down", "enter", "home", "end":
		return m.menuKey(p, k)
	}
	return nil
}
