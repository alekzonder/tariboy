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
	for w, want := range map[int]int{182: 36, 120: 36, 100: 30, 99: 99, 78: 78} {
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
			if strings.Contains(plain, "Review schema") {
				if !strings.HasPrefix(plain, "› ! ") || hits[y-1] != 0 || hits[y] != 1 || strings.Contains(line, "[48;") {
					t.Errorf("expected adjacent sessions with a leading cursor, got %q", line)
				}
			}
			if strings.Contains(plain, "Agents") && (rows[y-1] != "" || hits[y-1] != -1) {
				t.Errorf("missing group gap before %q", plain)
			}
		}
		if hits[at] != 1 {
			t.Fatal("cursor outside selected row")
		}
		view := strings.Split(ansi.Strip(m.sidebar(m.sideWidth())), "\n")
		if !strings.Contains(view[1], "All 3") || strings.Contains(view[1], "[All") || !strings.Contains(view[5], "First") {
			t.Error("unexpected header spacing", view)
		}
		for y, i := range m.sideHits {
			if strings.Trim(view[y], " │") == "" {
				t.Fatal("clickable spacer", y, i)
			}
			if strings.Contains(view[y], "Review schema") && i != 1 {
				t.Fatal("wrong mouse target")
			}
		}
		m.click(strings.Index(view[1], "Needs you"), 1)
		if m.tab != 1 {
			t.Error("filter hit missed")
		}
		m.tab = 0
	}
}

func TestTUIOpenAgentStaysVisibleDuringMail(t *testing.T) {
	m := navModel(t)
	m.resize(145, 46)
	agent := func(name, status string) sessionRow {
		var a core.Agent
		a.Name, a.CWD = name, "/work/project"
		it := core.Iteration{ID: name, Trigger: "mail", Status: status}
		return sessionRow{target: target{"agent", name}, title: name, settings: a, latest: it, status: agentActivity(a, it)}
	}
	tasker := agent("tasker", "completed")
	other := agent("writer", "completed")
	m.replaceRows([]sessionRow{tasker, other})
	pressKey(m, tea.KeyTab, tea.ModShift)
	pressKey(m, tea.KeyEnter)
	m.input.SetValue("draft")
	m.replaceRows([]sessionRow{agent("writer", "running"), agent("tasker", "running")})
	view := ansi.Strip(m.sidebar(m.sideWidth()))
	if !strings.Contains(view, "tasker") || !strings.Contains(view, "Working · project") || strings.Contains(view, "writer") || m.focusedRow() != tasker.target {
		t.Fatalf("lost the open agent on the Ready tab:\n%s", view)
	}
	if !strings.Contains(view, "Ready 0 +1") || !strings.Contains(view, "Working 2") {
		t.Error(view)
	}
	pressKey(m, tea.KeyTab)
	pressKey(m, 'g', tea.ModCtrl)
	if m.focusedRow() != tasker.target || m.input.Value() != "draft" || m.tab != 3 {
		t.Fatal("lost agent, filter or draft after focus change")
	}
	m.replaceRows([]sessionRow{other, tasker})
	if len(m.filtered()) != 2 || m.focusedRow() != tasker.target || !strings.Contains(ansi.Strip(m.sidebar(m.sideWidth())), "Ready 2") {
		t.Fatal("completion did not restore normal filtering", m.tab, len(m.filtered()), m.focusedRow(), ansi.Strip(m.sidebar(m.sideWidth())))
	}
	pressKey(m, tea.KeyTab, tea.ModShift)
	if len(m.filtered()) != 0 {
		t.Fatal("explicit Working filter included an idle agent")
	}
	m.replaceRows([]sessionRow{other, agent("tasker", "running")})
	pressKey(m, tea.KeyRight)
	m.replaceRows([]sessionRow{other, tasker})
	if m.focusedRow() != tasker.target {
		t.Fatal("returning to the same agent lost it when work finished")
	}
}

func TestTUIOpenThreadStatusRespectsSearchAndRemoval(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.Status = "id", "Build", "generating"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.changeGroup(2, false)
	pressKey(m, tea.KeyEnter)
	th.Status = "permission"
	m.replaceRows([]sessionRow{threadRow(th)})
	if m.focusedRow() != m.selected || m.activity(m.current()) != "Approve" {
		t.Fatal("approval hid the open thread")
	}
	m.filter = "unrelated"
	if len(m.filtered()) != 0 {
		t.Fatal("search must still exclude the open thread")
	}
	m.filter = ""
	m.replaceRows(nil)
	if m.selected.id != "" || len(m.filtered()) != 0 {
		t.Fatal("removed thread still present")
	}
}

func TestTUIChatOnlyHint(t *testing.T) {
	m := navModel(t)
	m.resize(120, 32)
	m.open(target{"thread", "chat"})
	typeKeys(m, "draft")
	if !strings.Contains(m.View().Content, "^X O Chat only") {
		t.Fatal(m.View().Content)
	}
	m.click(m.sideWidth()-5, m.height-1)
	if m.sideWidth() != 0 || m.top() != nil || m.input.Value() != "draft" {
		t.Fatal("click did not switch to chat with the draft")
	}
}

func TestTUIAgentThreads(t *testing.T) {
	m := navModel(t)
	m.resize(120, 32)
	thread := func(id, owner, status string) sessionRow {
		var th core.Thread
		th.ID, th.NativeTitle, th.Agent, th.Status = id, id, owner, status
		return threadRow(th)
	}
	agent := sessionRow{target: target{"agent", "bot"}, title: "bot", settings: core.Agent{}, status: "Working"}
	other := sessionRow{target: target{"agent", "other"}, title: "other", settings: core.Agent{}, status: "Idle"}
	free := thread("free", "", "ready")
	first := thread("pending", "bot", "permission")
	second := thread("test", "bot", "completed")
	foreign := thread("hidden", "other", "ready")
	m.replaceRows([]sessionRow{free, first, foreign, second, agent, other})
	view := func() string { return ansi.Strip(m.View().Content) }
	if len(m.filtered()) != 3 || !strings.Contains(view(), "All 3") || !strings.Contains(view(), "Needs you 1") || strings.Contains(view(), "pending") {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyEnter)
	typeKeys(m, "draft")
	pressKey(m, tea.KeyTab)
	pressKey(m, 'g', tea.ModCtrl)
	typeKeys(m, "/hidden")
	if len(m.filtered()) != 0 || !strings.Contains(view(), "0/3") {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyEsc)
	pressKey(m, tea.KeyTab)
	typeKeys(m, "/bot")
	pressKey(m, tea.KeyDown)
	if m.focusedRow() != agent.target || !strings.Contains(view(), "t Threads") {
		t.Fatal(view())
	}
	typeKeys(m, "t")
	if len(m.filtered()) != 2 || m.focusedRow() != first.target || !strings.Contains(view(), "Agents / bot") || m.input.Value() != "draft" {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyTab)
	if len(m.filtered()) != 1 || m.focusedRow() != first.target {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyTab, tea.ModShift)
	typeKeys(m, "/test")
	if !strings.Contains(view(), "1/2") {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyEnter)
	if m.selected != second.target || m.drafts[free.target] != "draft" {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyLeft)
	pressKey(m, tea.KeyEsc)
	if len(m.filtered()) != 2 {
		t.Fatal("Esc should clear only the nested search")
	}
	pressKey(m, tea.KeyEsc)
	if m.focusedRow() != agent.target || !m.byProject || m.filter != "bot" || m.tab != 1 || m.selected != second.target {
		t.Fatal(view())
	}
	pressKey(m, tea.KeyEnter)
	if m.selected != agent.target {
		t.Fatal("Enter should still open the agent")
	}
}

func TestTUIAgentThreadsMouseAndRefresh(t *testing.T) {
	m := navModel(t)
	m.resize(30, 14)
	agent := sessionRow{target: target{"agent", "bot"}, title: "bot", settings: core.Agent{}, status: "Idle"}
	m.replaceRows([]sessionRow{agent})
	for y, line := range strings.Split(ansi.Strip(m.View().Content), "\n") {
		if x := strings.Index(line, "0 ›"); x >= 0 && strings.Contains(line, "bot") {
			m.click(x, y)
			break
		}
	}
	if !strings.Contains(ansi.Strip(m.View().Content), "No threads") || m.selected.id != "" {
		t.Fatal(ansi.Strip(m.View().Content))
	}
	var th core.Thread
	th.ID, th.Agent, th.Status = "one", "bot", "ready"
	one := threadRow(th)
	m.replaceRows([]sessionRow{one, agent})
	th.ID = "two"
	m.replaceRows([]sessionRow{threadRow(th), one, agent})
	if m.focusedRow() != one.target {
		t.Fatal("lost cursor after refresh")
	}
	m.click(2, 0)
	if m.focusedRow() != agent.target {
		t.Fatal("back link did not return to owner")
	}
	m.open(one.target)
	pressKey(m, tea.KeyTab)
	if m.focusedRow() != one.target {
		t.Fatal("direct open did not reveal the thread")
	}
	pressKey(m, tea.KeyEsc)
	pressKey(m, tea.KeyEsc)
	pressKey(m, tea.KeyTab)
	if m.focusedRow() != one.target {
		t.Fatal("returning from chat only lost the open thread")
	}
	m.replaceRows(nil)
	if m.selected.id != "" || strings.Contains(ansi.Strip(m.View().Content), "Agents / bot") {
		t.Fatal("removed agent is still open")
	}
}

func TestTUIAgentThreadsApprovalFilter(t *testing.T) {
	m := navModel(t)
	agent := sessionRow{target: target{"agent", "bot"}, title: "bot", settings: core.Agent{}, status: "Working"}
	var th core.Thread
	th.ID, th.Agent, th.Status = "one", "bot", "permission"
	m.replaceRows([]sessionRow{threadRow(th), agent})
	pressKey(m, tea.KeyEnter)
	pressKey(m, tea.KeyTab)
	m.changeGroup(2, false)
	if len(m.filtered()) != 0 {
		t.Error("Working included an agent waiting for approval")
	}
	m.changeGroup(1, false)
	th.Status = "generating"
	m.replaceRows([]sessionRow{threadRow(th), agent})
	if m.focusedRow() != agent.target || !strings.Contains(ansi.Strip(m.View().Content), "Needs you 0 +1") {
		t.Error("resolving the approval hid the open agent")
	}
	m.changeGroup(0, false)
	typeKeys(m, "t")
	pressKey(m, tea.KeyTab)
	if !strings.Contains(ansi.Strip(m.View().Content), "No matches · Esc Back") {
		t.Error("empty status filter must explain how to return to the agent")
	}
	pressKey(m, tea.KeyEsc)
	if m.focusedRow() != agent.target {
		t.Error("Esc did not return to the agent")
	}
}

func TestTUICompactProjectLabels(t *testing.T) {
	m := navModel(t)
	m.resize(30, 14)
	var th core.Thread
	th.ID, th.Title, th.CWD, th.Status = "id", "Обновить документацию", "/home/user/github/проект", "ready"
	m.sessions = []sessionRow{threadRow(th)}
	m.changeGroup(0, true)
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "/github/проект") || !strings.Contains(view, "Обновить") || strings.Contains(view, "Idle · t…") {
		t.Fatal(view)
	}
	line := strings.Split(view, "\n")[1]
	m.click(strings.Index(line, "›"), 1)
	if m.tab != 2 || !strings.Contains(ansi.Strip(m.View().Content), "Working 0") {
		t.Fatal("overflow arrow did not reveal the first hidden filter")
	}
}

func TestTUIFilterOverflow(t *testing.T) {
	m := navModel(t)
	m.resize(114, 36)
	m.sessions = make([]sessionRow, 11)
	for i := range m.sessions {
		m.sessions[i].status = "Idle"
	}
	for i := range filters {
		m.changeGroup(i, false)
		line := strings.Split(ansi.Strip(m.sidebar(m.sideWidth())), "\n")[filterRow]
		if !strings.Contains(line, filters[i]) || i < 2 && !strings.Contains(line, "›") {
			t.Errorf("missing active filter or overflow: %q", line)
		}
	}
}

func TestTUIReadableTitle(t *testing.T) {
	m := navModel(t)
	m.resize(120, 32)
	var th core.Thread
	th.ID, th.Title, th.Status = "id", "Сохранить черновик при обрыве связи", "ready"
	m.sessions = []sessionRow{threadRow(th)}
	view := ansi.Strip(m.sidebar(m.sideWidth()))
	if !strings.Contains(view, "Сохранить черновик при обрыв…") {
		t.Error(view)
	}
}

func TestTUIArchive(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Title, th.NativeTitle, th.CWD = "id", "Release", "Планы", "/private"
	m.replaceRows([]sessionRow{threadRow(th)})
	pressKey(m, tea.KeyEnter)
	m.input.SetValue("draft")
	pressKey(m, tea.KeyTab)
	th.ArchivedAt = "2026-01-02T00:00:00Z"
	m.replaceRows([]sessionRow{threadRow(th)})
	if len(m.filtered()) != 0 {
		t.Fatal("archived thread pinned")
	}
	pressKey(m, 'A')
	if len(m.filtered()) != 1 {
		t.Fatal("missing archived thread")
	}
	for _, q := range []string{"private", "id"} {
		m.filter = q
		if len(m.filtered()) != 0 {
			t.Fatal(q)
		}
	}
	m.filter = "пла"
	if len(m.filtered()) != 1 {
		t.Fatal("native title")
	}
	pressKey(m, tea.KeyEnter)
	if key, _ := m.destination(); key != "" {
		t.Fatal(key)
	}
	m.historyInfo = ""
	typeKeys(m, "x")
	m.Update(tea.PasteMsg{Content: "overwritten"})
	if m.input.Value() != "draft" || strings.Contains(m.emptyFeed(), "Send") || strings.Contains(m.conversation(), "draft") {
		t.Fatal("archived conversation still editable", m.input.Value(), m.emptyFeed())
	}
	pressKey(m, tea.KeyEsc)
	pressKey(m, tea.KeyEsc)
	pressKey(m, tea.KeyEsc)
	if len(m.filtered()) != 0 || m.input.Value() != "draft" {
		t.Fatal("archive navigation lost draft")
	}
}
