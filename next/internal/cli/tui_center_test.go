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

func TestTUICommandCenterFocusAndSpacing(t *testing.T) {
	m := navModel(t)
	m.sessions = []sessionRow{
		{target: target{"thread", "a"}, title: "First", status: "Idle"},
		{target: target{"thread", "b"}, title: "Review schema", status: "Approve"},
		{target: target{"agent", "c"}, title: "Worker", status: "Working"},
	}
	for _, w := range []int{120, 78} {
		m.resize(w, 32)
		m.cursor = 0
		pressKey(m, tea.KeyDown)
		width := m.sideWidth() - 3
		rows, hits, at := m.centerRows(m.sessions, width, w < 100)
		for y, line := range rows {
			plain := ansi.Strip(line)
			if hits[y] == 1 {
				style := highlight.Bold(strings.Contains(plain, "Review schema"))
				if line != style.Width(width).Render(strings.TrimRight(plain, " ")) {
					t.Errorf("selection must be a single style across the whole row: %q", line)
				}
			}
			if strings.Contains(plain, "Review schema") || strings.Contains(plain, "Agents") {
				if y == 0 || rows[y-1] != "" || hits[y-1] != -1 {
					t.Errorf("missing gap before %q", plain)
				}
			}
		}
		if hits[at] != 1 {
			t.Fatal("cursor outside selected row")
		}
		view := strings.Split(ansi.Strip(m.sidebar(m.sideWidth())), "\n")
		if strings.Trim(view[2], " │") != "" {
			t.Error("header runs into filters")
		}
		for y, i := range m.sideHits {
			if strings.Trim(view[y], " │") == "" {
				t.Fatal("clickable spacer", y, i)
			}
			if strings.Contains(view[y], "Review schema") && i != 1 {
				t.Fatal("wrong mouse target")
			}
		}
		m.click(strings.Index(view[3], "Needs you"), 3)
		if m.tab != 1 {
			t.Error("filter hit missed")
		}
		m.tab = 0
	}
}
