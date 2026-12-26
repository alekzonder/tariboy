package cli

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *workspace) onSide() bool {
	if p := m.top(); p != nil {
		return p.side
	}
	return m.side
}

func (m *workspace) switchPane() tea.Cmd {
	m.search = false
	if p := m.top(); p != nil {
		p.side = !p.side
		if p.form != nil {
			if !p.side {
				return p.form.input.Focus()
			}
			p.form.input.Blur()
		}
		return nil
	}
	return m.focus(!m.side)
}

func (m *workspace) selectSession(t target) tea.Cmd {
	return m.leave(m.pages, func() tea.Cmd {
		m.search = false
		m.notice = ""
		if !slices.ContainsFunc(m.sessions, func(s sessionRow) bool { return s.target == t }) {
			m.notice = "Session no longer available"
			return nil
		}
		if t == m.selected {
			m.pages = nil
			return m.focus(false)
		}
		return m.open(t)
	})
}

func (m *workspace) quit() tea.Cmd {
	draft := m.input.Value() != "" || len(m.sending) > 0
	for t, text := range m.drafts {
		if t != m.selected && text != "" {
			draft = true
			break
		}
	}
	if draft {
		return m.confirmForm("Exit workspace · Unsent drafts", "Discard drafts and exit", "Closing Tariboy will discard unsent messages in all sessions.", false, func() tea.Cmd { return tea.Quit })
	}
	return tea.Quit
}

func (m *workspace) back() tea.Cmd {
	n := len(m.pages) - 1
	return m.leave(m.pages[n:], func() tea.Cmd {
		m.notice = ""
		m.pages = m.pages[:n]
		return nil
	})
}

// Check every page the action would remove, including forms behind a picker.
func (m *workspace) leave(pages []*page, proceed apply) tea.Cmd {
	for _, p := range pages {
		if p.form == nil || !p.form.changed(p) {
			continue
		}
		m.notice = ""
		keep := func() tea.Cmd {
			m.pages = m.pages[:len(m.pages)-1]
			if m.onSide() {
				return m.switchPane()
			}
			return nil
		}
		discard := func() tea.Cmd {
			m.pages = m.pages[:len(m.pages)-1]
			return proceed()
		}
		m.menu("Leave without saving?", []choice{
			{"Keep editing", "Return to the form", keep},
			{"Discard changes", "Unsaved edits will be lost", discard},
		})
		m.top().confirm = true
		return nil
	}
	return proceed()
}

func (m *workspace) searchPage(p *page, items []choice) tea.Cmd {
	s := &page{actions: p.actions, title: p.title, all: items, items: items}
	m.pages = append(m.pages, s)
	return nil
}

func (p *page) filterItems(text string) {
	p.query = text
	p.cursor = 0
	p.items = nil
	query := strings.ToLower(strings.ReplaceAll(text, "_", "-"))
	for _, it := range p.all {
		if strings.Contains(strings.ToLower(strings.ReplaceAll(it.label, "_", "-")), query) || strings.Contains(p.aliases[it.label], query) || p.actions && strings.Contains(strings.ToLower(actionLabels[it.label]), query) {
			p.items = append(p.items, it)
		}
	}
}

func deleteRune(text string) string {
	r := []rune(text)
	return string(r[:max(0, len(r)-1)])
}

func (m *workspace) choose(p *page, i int) tea.Cmd {
	item := p.items[i]
	if p.all != nil {
		m.pages = m.pages[:len(m.pages)-1]
	} else {
		p.cursor = i
	}
	return item.run()
}

func (m *workspace) menuKey(p *page, k tea.KeyPressMsg) tea.Cmd {
	n := len(p.items)
	if p.all != nil {
		if k.String() == "backspace" {
			if p.slash && p.query == "" {
				return m.back()
			}
			p.filterItems(deleteRune(p.query))
			return nil
		}
		if k.Text != "" {
			p.filterItems(p.query + k.Text)
			return nil
		}
	} else if k.String() == "/" {
		choices := make([]choice, len(p.items))
		for i, it := range p.items {
			choices[i] = choice{it.label, it.detail, func() tea.Cmd { return m.choose(p, i) }}
		}
		return m.searchPage(p, append(choices, p.extra...))
	}
	if n == 0 {
		return nil
	}
	switch k.String() {
	case "up":
		p.cursor = (p.cursor + n - 1) % n
	case "down":
		p.cursor = (p.cursor + 1) % n
	case "home":
		p.cursor = 0
	case "end":
		p.cursor = n - 1
	case "enter":
		return m.choose(p, p.cursor)
	}
	return nil
}

// A lookup may finish while another page covers it or the sidebar has focus.
// Its callback pushes one result page, which takes the loading page's place.
func (m *workspace) loadPage(title string, load func() apply) tea.Cmd {
	m.showText(title, "Loading…")
	pending := m.top()
	pending.loading = true
	return func() tea.Msg {
		show := load()
		return apply(func() tea.Cmd {
			i := slices.Index(m.pages, pending)
			if i < 0 {
				return nil
			}
			cmd := show()
			m.pages[i] = m.top()
			m.pages[i].side = pending.side
			m.pages = m.pages[:len(m.pages)-1]
			return cmd
		})
	}
}
