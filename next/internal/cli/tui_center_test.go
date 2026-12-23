package cli

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/charmbracelet/x/ansi"
)

func TestTUICommandCenter(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.CWD, th.Status = "id", "Review", "/z/app", "ready"
	var a core.Agent
	a.Name, a.CWD = "worker", "/a/app"
	m.sessions = []sessionRow{threadRow(th), {target: target{"agent", a.Name}, title: a.Name, settings: a, status: "Failed"}}
	for w, want := range map[int]int{120: 36, 100: 30, 99: 99, 78: 78} {
		m.resize(w, 32)
		if m.sideWidth() != want {
			t.Errorf("%d: %d", w, m.sideWidth())
		}
	}
	m.resize(120, 32)
	view := func() string { return ansi.Strip(m.View().Content) }
	if !strings.Contains(view(), "by Type") || !strings.Contains(view(), "Needs you 1") {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyEnter)
	epoch := m.epoch
	pressKey(m, tea.KeyLeft)
	pressKey(m, 'g', tea.ModCtrl)
	if m.cursor != 1 || !strings.Contains(view(), "a/app") || !strings.Contains(view(), "z/app") {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyRight)
	if m.onSide() || m.epoch != epoch {
		t.Fatal("reopened active thread")
	}
	pressKey(m, tea.KeyLeft)
	pressKey(m, tea.KeyDown)
	pressKey(m, tea.KeyEsc)
	if m.selected.id != "id" || m.sideWidth() != 0 {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyLeft)
	pressKey(m, tea.KeyTab)
	if rows := m.filtered(); len(rows) != 1 || rows[0].id != "worker" {
		t.Fatal(view())
	}
	for y, line := range strings.Split(view(), "\n") {
		if strings.Contains(line, "worker") {
			m.click(3, y)
			break
		}
	}
	if m.selected.id != "worker" || m.onSide() {
		t.Fatal(view())
	}
}

func TestTUIShortcuts(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "abc"})
	typeKeys(m, "?")
	if !strings.Contains(m.View().Content, "Keyboard shortcuts") || m.input.Value() != "" {
		t.Fatal(m.View().Content)
	}
	pressKey(m, tea.KeyEsc)
	typeKeys(m, "/workspace")
	pressKey(m, tea.KeyEnter)
	if m.top() == nil || m.input.Value() != "" || m.busy {
		t.Fatal("slash failed")
	}
	pressKey(m, tea.KeyEsc)
	typeKeys(m, "/tmp/foo")
	pressKey(m, tea.KeyEsc)
	if m.input.Value() != "/tmp/foo" || m.onSide() {
		t.Fatal("lost path")
	}
	m.input.Reset()
	m.Update(tea.PasteMsg{Content: "/new"})
	if m.top() != nil || m.input.Value() != "/new" {
		t.Fatal("paste ran command")
	}
	pressKey(m, 'x', tea.ModCtrl)
	typeKeys(m, "a")
	if !m.onSide() || m.input.Value() != "/new" {
		t.Fatal("chord lost draft")
	}
}

func TestTUILongProjectNames(t *testing.T) {
	m := navModel(t)
	m.resize(120, 32)
	for _, id := range []string{"teamA", "teamB"} {
		var th core.Thread
		th.ID, th.Title, th.CWD, th.Status = id, "work", "/a/very/long/shared/working/directory/"+id+"/app", "ready"
		m.sessions = append(m.sessions, threadRow(th))
	}
	for _, byProject := range []bool{false, true} {
		m.changeGroup(0, byProject)
		selected := m.focusedRow()
		m.replaceRows([]sessionRow{m.sessions[1], m.sessions[0]})
		if m.focusedRow() != selected {
			t.Fatal("live reorder changed selection")
		}
		view := ansi.Strip(m.sidebar(m.sideWidth()))
		if !strings.Contains(view, "teamA/app") || !strings.Contains(view, "teamB/app") {
			t.Error("ambiguous projects", m.byProject)
		}
	}
}
