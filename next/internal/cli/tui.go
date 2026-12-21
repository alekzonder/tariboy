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
	m := newWorkspace(ctx, o, c, commands)
	_, err = tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out)).Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return dk.New("tui.terminal", "Unable to run the interactive terminal").WithCause(err)
	}
	return nil
}

type target struct{ kind, id string }
type choice struct {
	label, detail string
	run           func() tea.Cmd
}
type page struct {
	title  string
	items  []choice
	cursor int
	text   *viewport.Model
	form   *commandForm
	locked bool
}
type workspace struct {
	sideHits               map[int]int
	toolHits               map[int]int
	toggled                map[int]bool
	ctx                    context.Context
	opts                   options
	config                 config.Config
	commands               remote.Catalog
	width, height          int
	sessions               []sessionRow
	selected               target
	cursor                 int
	side, search, expanded bool
	filter, notice         string
	input                  textarea.Model
	drafts                 map[target]string
	feed                   viewport.Model
	events                 timeline
	conversations          map[string]conversation
	cursorRPC              core.ThreadCursor
	iteration              core.Iteration
	journal                string
	epoch                  int
	stop                   context.CancelFunc
	pages                  []*page
	busy                   bool
	refreshing             bool
	lastKey                time.Time
}

func editor() textarea.Model {
	input := textarea.New()
	input.SetPromptFunc(2, func(p textarea.PromptInfo) string {
		if p.LineNumber == 0 {
			return "❯ "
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
	m := &workspace{ctx: ctx, opts: o, config: c, commands: commands, side: true, input: editor(), feed: viewport.New(), drafts: map[target]string{}, conversations: map[string]conversation{}, lastKey: time.Now()}

	m.resize(80, 24)
	return m
}

type tick time.Time
type apply func() tea.Cmd

func pulse() tea.Cmd               { return tea.Tick(3*time.Second, func(t time.Time) tea.Msg { return tick(t) }) }
func (m *workspace) Init() tea.Cmd { return tea.Batch(m.refresh(), pulse()) }
func (m *workspace) top() *page {
	if len(m.pages) > 0 {
		return m.pages[len(m.pages)-1]
	}
	return nil
}

func (m *workspace) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch x := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(x.Width, x.Height)
	case tea.KeyPressMsg:
		m.lastKey = time.Now()
		return m, m.key(x)
	case tick:
		if time.Since(m.lastKey) < time.Minute {
			return m, tea.Batch(pulse(), m.refresh())
		}
		return m, pulse()
	case apply:
		return m, x()
	case streamUpdate:
		return m, m.receive(x)
	case tea.MouseClickMsg:
		if x.Button == tea.MouseLeft {
			return m, m.click(x.X, x.Y)
		}
	case tea.MouseWheelMsg:
		if p := m.top(); p != nil {
			if p.text != nil {
				*p.text, _ = p.text.Update(x)
			}
		} else {
			m.feed, _ = m.feed.Update(x)
		}
		return m, nil
	default:
		return m, m.edit(msg)
	}
	return m, nil
}

func (m *workspace) edit(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "ctrl+v" {
		return m.paste(textarea.Paste)
	}
	var cmd tea.Cmd
	if p := m.top(); p != nil {
		if p.form != nil {
			p.form.input, cmd = p.form.input.Update(msg)
		}
	} else if !m.side {
		m.input, cmd = m.input.Update(msg)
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
			if m.epoch != epoch || m.top() != p || p != nil && p.cursor != field {
				return nil
			}
			return m.edit(msg)
		})
	}
}

func (m *workspace) focus(side bool) tea.Cmd {
	m.side = side || m.selected.id == ""
	m.search = false
	if m.side {
		m.input.Blur()
		return nil
	}
	return m.input.Focus()
}

func (m *workspace) key(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if p := m.top(); p != nil && p.locked {
		m.notice = "Waiting for one-time credentials…"
		return nil
	}
	if key == "ctrl+c" {
		return tea.Quit
	}
	if key == "esc" {
		m.notice = ""
		if len(m.pages) > 0 {
			m.pages = m.pages[:len(m.pages)-1]
			return nil
		}
		if m.search || m.side {
			m.filter = ""
			m.cursor = 0
		}
		return m.focus(true)
	}
	if p := m.top(); p != nil {
		return m.pageKey(p, k)
	}
	if m.search {
		return m.searchKey(k)
	}
	switch key {
	case "ctrl+k":
		return m.sections()
	case "f1":
		return m.showText("Keyboard", tuiHelp)
	case "f2":
		return m.actions()
	case "f3":
		return m.form("thread create", nil)
	case "f4":
		return m.form("agent create", nil)
	case "f5":
		return m.refresh()
	case "f6":
		if m.selected.id != "" {
			return m.settings()
		}
	case "ctrl+t":
		m.expanded = !m.expanded
		clear(m.toggled)
		m.renderFeed()
	case "pgup":
		m.feed.PageUp()
	case "pgdown":
		m.feed.PageDown()
	case "ctrl+end":
		m.feed.GotoBottom()
	case "tab":
		return m.focus(!m.side)
	default:
		if m.side {
			return m.sideKey(k)
		}
		if key == "enter" {
			return m.send()
		}
		return m.edit(k)
	}
	return nil
}

func (m *workspace) searchKey(k tea.KeyPressMsg) tea.Cmd {
	switch k.String() {
	case "enter", "down":
		m.search = false
	case "backspace":
		r := []rune(m.filter)
		if len(r) > 0 {
			m.filter = string(r[:len(r)-1])
		}
	default:
		m.filter += k.Text
	}
	m.cursor = 0
	return nil
}

func (m *workspace) sideKey(k tea.KeyPressMsg) tea.Cmd {
	rows := m.filtered()
	switch k.String() {
	case "/":
		m.search = true
	case "up":
		m.cursor = max(0, m.cursor-1)
	case "down":
		m.cursor = min(len(rows), m.cursor+1)
	case "home":
		m.cursor = 0
	case "end":
		m.cursor = len(rows)
	case "enter":
		if m.cursor >= len(rows) {
			return m.sections()
		}
		return m.open(rows[m.cursor].target)
	}
	return nil
}

func (m *workspace) pageKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	if p.form != nil {
		return m.formKey(p, k)
	}
	if p.text != nil {
		*p.text, _ = p.text.Update(k)
		return nil
	}
	switch k.String() {
	case "up", "shift+tab":
		p.cursor = max(p.cursor-1, 0)
	case "down", "tab":
		p.cursor = min(p.cursor+1, len(p.items)-1)
	case "home":
		p.cursor = 0
	case "end":
		p.cursor = len(p.items) - 1
	case "enter":
		if len(p.items) > 0 {
			return p.items[p.cursor].run()
		}
	}
	return nil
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

func (m *workspace) filtered() []sessionRow {
	if m.filter == "" {
		return m.sessions
	}
	var result []sessionRow
	for _, s := range m.sessions {
		if strings.Contains(strings.ToLower(s.title+" "+s.id), strings.ToLower(m.filter)) {
			result = append(result, s)
		}
	}
	return result
}

func (m *workspace) click(x, y int) tea.Cmd {
	if p := m.top(); p != nil {
		if x < m.sideWidth() || y < 3 || y >= m.height-3 || p.text != nil {
			return nil
		}
		if p.form != nil {
			i := max(0, p.cursor-max(1, m.height-13)+1) + y - 3
			if i < len(p.form.def.Fields) {
				p.form.move(p, i)
			}
			return nil
		}
		i := max(0, p.cursor-max(1, (m.height-6)/2)+1) + (y-3)/2
		if i < len(p.items) {
			p.cursor = i
			return p.items[i].run()
		}
		return nil
	}
	if x < m.sideWidth() {
		switch y {
		case 3:
			m.focus(true)
			m.search = true
			return nil
		case m.height - 5:
			return m.sections()
		}
		if i, ok := m.sideHits[y]; ok {
			if i == -1 {
				return m.form("thread create", nil)
			}
			if i == -2 {
				return m.form("agent create", nil)
			}
			rows := m.filtered()
			if i < len(rows) {
				m.cursor = i
				return m.open(rows[i].target)
			}
		}
		return nil
	}
	if y >= 3 && y < 3+m.feed.Height() {
		if i, ok := m.toolHits[m.feed.YOffset()+y-3]; ok {
			m.toggled[i] = !m.toggled[i]
			m.renderFeed()
		}
		return nil
	}
	return m.focus(false)
}
