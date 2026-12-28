package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestTUIScroll(t *testing.T) {
	m := navModel(t)
	a := target{"thread", "a"}
	m.open(a)
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "message", Text: strings.Repeat("x\n", 90)}}}})
	if !m.feed.AtBottom() {
		t.Fatal("not following")
	}
	pressKey(m, tea.KeyHome, tea.ModCtrl)
	if m.feed.YOffset() != 0 {
		t.Fatal("not at top")
	}
	pressKey(m, tea.KeyDown, tea.ModShift)
	if m.feed.YOffset() != 1 {
		t.Fatal("expected a single line")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "delta", Text: "first"}, {Kind: "delta", Text: "second"}}}})
	if m.feed.YOffset() != 1 || !strings.Contains(m.View().Content, "1 new") {
		t.Fatal("lost reading position or counted fragments")
	}
	m.open(target{"thread", "b"})
	m.open(a)
	if m.feed.YOffset() != 1 || !strings.Contains(m.View().Content, "1 new") {
		t.Fatal("did not restore scroll")
	}
	pressKey(m, tea.KeyEnd, tea.ModCtrl)
	if !m.feed.AtBottom() || strings.Contains(m.View().Content, "1 new") {
		t.Fatal("not following")
	}
}

func TestTUIHistory(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID, th.Status = "a", "s", "unloaded"
	th.History = harnesskit.Supported
	events := []harnesskit.Event{{Kind: "user", Text: "question"}, {Kind: "message", ItemID: "1", Text: "answer"}}
	s := threadSnapshot{thread: th, history: events}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if !strings.Contains(m.feed.GetContent(), "question") {
		t.Fatal("no unloaded history")
	}
	s.thread.Status = "ready"
	s.batch = core.ThreadBatch{RunID: "r", Seq: 2, Events: []harnesskit.Event{{Kind: "delta", Text: "answer", ItemID: "1"}, {Kind: "done"}}}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if strings.Count(m.feed.GetContent(), "answer") != 1 || m.cursorRPC.After != 2 {
		t.Fatal("duplicate replay", m.feed.GetContent())
	}
	s.thread.Status = "generating"
	s.thread.RequestID = "turn"
	s.history = append(events, harnesskit.Event{Kind: "message", ItemID: "2", Text: "partial"})
	s.batch.Events = append(s.batch.Events, harnesskit.Event{Kind: "delta", ItemID: "2", RequestID: "turn", Text: "partial text"})
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if strings.Count(m.feed.GetContent(), "partial") != 1 || !strings.Contains(m.feed.GetContent(), "partial text") {
		t.Fatal(m.feed.GetContent())
	}
	m.open(target{"thread", "b"})
	m.receive(streamUpdate{epoch: m.epoch - 1, data: s})
	if strings.Contains(m.feed.GetContent(), "question") {
		t.Fatal("wrong session")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{}})
	if !strings.Contains(m.feed.GetContent(), "first message") {
		t.Fatal("empty state")
	}
}

func TestTUIHistoryInFlight(t *testing.T) {
	m := navModel(t)
	m.resize(120, 36)
	var th core.Thread
	th.ID, th.SessionID, th.Status = "t", "s", "unloaded"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(target{"thread", "t"})
	m.input.SetValue("next")
	if m.send() != nil || m.input.Value() != "next" || strings.Contains(m.View().Content, "Enter Send") {
		t.Fatal("sending available during history read", m.View().Content)
	}
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{thread: th, info: "History unavailable · F5 retry", batch: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "message", Text: "live"}}}}})
	if !strings.Contains(m.View().Content, "F5 retry") || !strings.Contains(m.feed.GetContent(), "live") || m.send() == nil {
		t.Fatal("history error blocked live conversation")
	}
}

func TestTUIToolDetails(t *testing.T) {
	var l timeline
	code := 1
	l.add([]harnesskit.Event{{Kind: "tool", Text: "commandExecution", Detail: "$ git status", ItemID: "exec-1"}, {Kind: "result", Status: "failed", ExitCode: &code, ItemID: "exec-1"}})
	if len(l) != 1 {
		t.Fatal(l)
	}
	for _, expanded := range []bool{false, true} {
		line := eventLine(l[0], expanded, 80)
		if !strings.Contains(line, "$ git status") || !strings.Contains(line, "exit 1") || strings.Contains(line, "exec-1") || strings.Contains(line, "Output unavailable") != expanded {
			t.Fatal(line)
		}
	}
}

func TestTUIReconcileQueuedHistory(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID, th.RequestID = "a", "s", "run"
	m.events = timeline{{Kind: "user", Text: "new prompt"}, {Kind: "delta", RequestID: "previous", Text: "absent from history"}}
	s := threadSnapshot{thread: th, history: []harnesskit.Event{
		{Kind: "message", SessionID: "s", RequestID: "old", ItemID: "1", Text: "earlier"},
		{Kind: "message", SessionID: "s", RequestID: "run", ItemID: "1", Text: "overlap"},
	}}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	for _, part := range []string{"over", "lap", " after"} {
		m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "delta", SessionID: "s", RequestID: "run", ItemID: "1", Text: part}}}})
	}
	feed := m.feed.GetContent()
	for _, want := range []string{"new prompt", "absent from history", "earlier", "overlap", "overlap after"} {
		if strings.Count(feed, want) != 1 {
			t.Errorf("want %q exactly once in %q", want, feed)
		}
	}
}

func TestTUIReconcileWithoutIDs(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID, th.RequestID = "a", "s", "run"
	m.events = timeline{{Kind: "user", Text: "question"}}
	s := threadSnapshot{thread: th, history: []harnesskit.Event{{Kind: "user", Text: "question"}, {Kind: "delta", SessionID: "s", Text: "some answer"}}}
	s.batch.Events = []harnesskit.Event{{Kind: "delta", SessionID: "s", RequestID: "run", Text: "some answer"}}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if feed := m.feed.GetContent(); strings.Count(feed, "question") != 1 || strings.Count(feed, "some answer") != 1 {
		t.Fatal(feed)
	}
}

func TestTUITrimWhileReading(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	m.events.add([]harnesskit.Event{{Kind: "message", Text: strings.Repeat("x", 160<<10)}, {Kind: "message", Text: strings.Repeat("retained\n", 90)}})
	m.renderFeed()
	m.feed.ScrollUp(30)
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: []harnesskit.Event{{Kind: "message", Text: strings.Repeat("y", 40<<10)}}}})
	if !strings.Contains(m.feed.View(), "retained") || m.unread != 1 {
		t.Fatal("reading position or count lost", m.feed.YOffset(), m.unread)
	}
}

func TestTUIExpandedMCPCall(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	call := `tb_example.echo({"text":"` + strings.Repeat("x", 160) + `","flag":true})`
	m.events.add([]harnesskit.Event{
		{Kind: "tool", Text: "mcpToolCall", Detail: "tb_example.echo", Call: call, ItemID: "exec-1", RequestID: "turn-1"},
		{Kind: "result", Status: "completed", ItemID: "exec-1", RequestID: "turn-1"},
	})
	m.renderFeed()
	if s := m.feed.GetContent(); !strings.Contains(s, "tb_example.echo") || strings.Contains(s, "text") {
		t.Fatal(s)
	}
	pressKey(m, 't', tea.ModCtrl)
	s := strings.ReplaceAll(m.feed.GetContent(), "\n", "")
	if !strings.Contains(s, call) || !strings.Contains(s, "completed") || strings.Contains(s, "turn-1") || strings.Contains(s, "$ ") {
		t.Fatal(s)
	}
}

func TestTUIExpandedCommand(t *testing.T) {
	const command = "git status --short; ./scripts/check --mode=full\nprintf 'готово'"
	var l timeline
	l.add([]harnesskit.Event{
		{Kind: "tool", Text: "commandExecution", Detail: "$ git status --short ; …", Command: command, ItemID: "exec-1"},
		{Kind: "result", Status: "failed", ItemID: "exec-1"},
	})
	if collapsed := eventLine(l[0], false, 44); !strings.Contains(collapsed, "git status") || !strings.Contains(collapsed, "…") {
		t.Fatal(collapsed)
	}
	expanded := strings.ReplaceAll(eventLine(l[0], true, 80), "  failed\n       ", "\n")
	if !strings.Contains(expanded, "$ "+command) || strings.Contains(expanded, "…") || strings.Contains(expanded, "exec-1") {
		t.Fatal(expanded)
	}
	if expanded := eventLine(harnesskit.Event{Kind: "tool", Command: "custom --flag\x1b]52;bad"}, true, 44); strings.Contains(expanded, "\x1b]52") || !strings.Contains(expanded, "custom --flag") {
		t.Fatal(expanded)
	}
}

func TestTUICommandPreviewWidth(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	command := "git status --short; ./project/check " + strings.Repeat("argument ", 9) + "last-argument"
	m.events = timeline{{Kind: "tool", ItemID: "1", Detail: "$ git status --short ; …", Command: command, Status: "failed"}}
	m.resize(240, 32)
	if s := m.feed.GetContent(); !strings.Contains(s, "last-argument") || strings.Contains(s, "…") || strings.Count(s, "\n") != 1 {
		t.Fatal(s)
	}
	m.resize(80, 24)
	if s := m.feed.GetContent(); !strings.Contains(s, "project/check") || !strings.Contains(s, "…") || !strings.Contains(s, "failed") || strings.Count(s, "\n") != 1 {
		t.Fatal(s)
	}
	m.Update(tea.MouseClickMsg{X: 35, Y: feedTop, Button: tea.MouseLeft})
	if s := strings.ReplaceAll(m.feed.GetContent(), "\n       ", ""); !strings.Contains(s, "last-argument") || strings.Contains(s, "…") {
		t.Fatal(s)
	}
}

func TestTUIToolAnchor(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID = "a", "s"
	h := timeline{{Kind: "message", Text: strings.Repeat("before\n", 30)},
		{Kind: "tool", ItemID: "same", RequestID: "first", Command: "pwd", Status: "completed"},
		{Kind: "tool", ItemID: "same", RequestID: "second", Command: "date", Status: "completed"},
		{Kind: "message", Text: strings.Repeat("after\n", 30)}}
	send := func() { m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{thread: th, history: h}}) }
	send()
	pressKey(m, tea.KeyUp, tea.ModAlt)
	row := func() int {
		for i, line := range strings.Split(m.feed.View(), "\n") {
			if strings.Contains(line, "❯") && strings.Contains(line, "date") {
				return i
			}
		}
		return -1
	}
	start := row()
	if start < 0 {
		t.Fatal(m.feed.View())
	}
	pressKey(m, tea.KeyEnter)
	if row() != start || !strings.Contains(m.feed.View(), "Output unavailable") {
		t.Fatal(m.feed.View())
	}
	pressKey(m, tea.KeyF5)
	h = append(timeline{{Kind: "notice", Text: "earlier"}}, h...)
	send()
	if row() != start || strings.Count(m.feed.View(), "▾") != 1 {
		t.Fatal(m.feed.View())
	}
	pressKey(m, 't', tea.ModCtrl)
	if row() != start || strings.Count(m.feed.GetContent(), "▾") != 2 {
		t.Fatal(m.feed.View())
	}
	pressKey(m, tea.KeyEscape)
	pressKey(m, tea.KeyEnd, tea.ModCtrl)
	pressKey(m, 't', tea.ModCtrl)
	pressKey(m, 't', tea.ModCtrl)
	if !m.feed.AtBottom() {
		t.Fatal("no longer following")
	}
}

func TestTUIToolAtBottom(t *testing.T) {
	m := navModel(t)
	m.resize(80, 24)
	m.open(target{"thread", "a"})
	m.events = timeline{
		{Kind: "message", Text: strings.Repeat("before\n", 30)},
		{Kind: "result", ItemID: "a", Command: "pwd", Status: "completed"},
		{Kind: "result", ItemID: "b", Command: "date", Status: "completed", OutputPreview: "first\n2\n3\n4\n…\n22\n23\n24\nlast"},
		{Kind: "message", Text: strings.Repeat("after\n", 5)},
	}
	m.renderFeed()
	if !m.feed.AtBottom() {
		t.Fatal("should begin at bottom")
	}
	pressKey(m, tea.KeyUp, tea.ModAlt)
	pressKey(m, tea.KeyEnter)
	if got := m.feed.View(); !strings.Contains(got, "❯") || !strings.Contains(got, "$ date") || !strings.Contains(got, "first") || !strings.Contains(got, "last") {
		t.Fatal(got)
	}
	pressKey(m, tea.KeyEnd, tea.ModCtrl)
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: timeline{{Kind: "message", Text: "new tail"}}}})
	if !m.feed.AtBottom() || !strings.Contains(m.feed.View(), "new tail") {
		t.Fatal("Ctrl+End did not resume following")
	}
}

func TestTUIHistoryKeepsLiveApproval(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status = "x", "ready"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	s := threadSnapshot{thread: th}
	th.Status = "permission"
	th.Permissions = []harnesskit.Event{{PermissionID: "new"}}
	m.replaceRows([]sessionRow{threadRow(th)})
	m.restoreHistory(s)
	if m.current().status != "Approve" {
		t.Fatal("history replaced a live permission")
	}
}

func TestTUIReadingAnchor(t *testing.T) {
	m := navModel(t)
	m.resize(120, 32)
	m.open(target{"thread", "a"})
	m.history = timeline{{Kind: "message", Text: strings.Repeat("before ", 200)}, {Kind: "message", Text: "anchor"}, {Kind: "message", Text: strings.Repeat("after ", 400)}}
	m.renderFeed()
	before, _, _ := strings.Cut(m.feed.GetContent(), "anchor")
	m.feed.SetYOffset(strings.Count(before, "\n"))
	m.resize(42, 20)
	if !strings.Contains(strings.Split(m.feed.View(), "\n")[0], "anchor") {
		t.Fatal("resize lost place")
	}
}

func TestTUIReopenUnchangedHistory(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.SessionID, th.Harness, th.Status = "x", "s", "opencode", "ready"
	th.UpdatedAt = time.Now()
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	m.restoreHistory(threadSnapshot{thread: th, history: timeline{{Kind: "message", Text: "cached"}}})
	m.open(target{"thread", "other"})
	m.open(m.sessions[0].target)
	if m.waitingForHistory() || !strings.Contains(m.feed.GetContent(), "cached") {
		t.Fatal("warm switch blocked on history")
	}
	m.open(m.sessions[0].target)
	if !m.waitingForHistory() {
		t.Fatal("F5 did not request fresh history")
	}
}

func TestTUIRepeatedOpenCodeInput(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID, th.Harness = "a", "s", "opencode"
	s := threadSnapshot{thread: th, history: timeline{
		{Kind: "user", Text: "again", ItemID: "u1", SessionID: "s"},
		{Kind: "delta", Text: "first", ItemID: "m1", SessionID: "s"},
	}}
	s.batch.Events = timeline{
		{Kind: "user", Text: "again", RequestID: "r1", ClientRequestID: "a", SessionID: "s"},
		{Kind: "delta", Text: "first", RequestID: "r1", ItemID: "m1", SessionID: "s"},
		{Kind: "user", Text: "again", RequestID: "r2", ClientRequestID: "b", SessionID: "s"},
	}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if feed := m.feed.GetContent(); strings.Count(feed, "again") != 2 {
		t.Fatal(feed)
	}
	s.history = append(s.history, harnesskit.Event{Kind: "user", Text: "again", ItemID: "u2", SessionID: "s"}, harnesskit.Event{Kind: "delta", Text: "second", ItemID: "m2", SessionID: "s"})
	s.batch.Events = timeline{{Kind: "delta", Text: "second", RequestID: "r2", ItemID: "m2", SessionID: "s"}}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if feed := m.feed.GetContent(); strings.Count(feed, "again") != 2 || strings.Count(feed, "second") != 1 {
		t.Fatal(feed)
	}
}

func TestTUIModelShortcut(t *testing.T) {
	m := navModel(t)
	m.resize(132, 30)
	var th core.Thread
	th.ID, th.Harness, th.Status = "abc", "opencode", "ready"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	if !strings.Contains(m.chatShortcuts(), "F6 Model") {
		t.Fatal(m.chatShortcuts())
	}
	pressKey(m, tea.KeyF6)
	p := m.top()
	if p == nil || p.form.def.Fields[p.cursor].Key != "model" || !strings.Contains(m.View().Content, "F7 List") {
		t.Fatal(m.View().Content)
	}
}

func TestTUICancelledOpenCodeInput(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID, th.Harness = "a", "s", "opencode"
	s := threadSnapshot{thread: th, history: timeline{
		{Kind: "delta", Text: "before", ItemID: "a", SessionID: "s"},
		{Kind: "user", Text: "repeat", ItemID: "u1", SessionID: "s"},
		{Kind: "user", Text: "repeat", ItemID: "u2", SessionID: "s"},
		{Kind: "delta", Text: "after", ItemID: "b", SessionID: "s"},
	}}
	s.batch.Events = timeline{
		{Kind: "delta", Text: "before", ItemID: "a", SessionID: "s"},
		{Kind: "user", Text: "repeat", RequestID: "r1", ClientRequestID: "a", SessionID: "s"},
		{Kind: "done", Status: "cancelled", RequestID: "r1", SessionID: "s"},
		{Kind: "user", Text: "repeat", RequestID: "r2", ClientRequestID: "b", SessionID: "s"},
		{Kind: "delta", Text: "after", ItemID: "b", SessionID: "s"},
	}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if feed := m.feed.GetContent(); strings.Count(feed, "repeat") != 2 || !strings.HasSuffix(strings.TrimSpace(feed), "after") {
		t.Fatal(feed)
	}
}

func TestTUIReflowInsideLongMessage(t *testing.T) {
	m := navModel(t)
	m.resize(95, 25)
	for _, id := range []string{"a", "b"} {
		var th core.Thread
		th.ID, th.Status = id, "ready"
		m.sessions = append(m.sessions, threadRow(th))
	}
	m.open(m.sessions[0].target)
	row := strings.Repeat("слово ", 10) + "\n"
	m.history = timeline{{Kind: "user", Text: strings.Repeat(row, 80) + "reading here\n" + strings.Repeat(row, 70)}}
	m.renderFeed()
	before, _, _ := strings.Cut(m.feed.GetContent(), "reading here")
	m.feed.SetYOffset(strings.Count(before, "\n"))
	for _, width := range []int{48, 34, 120, 90} {
		if width == 34 {
			m.open(m.sessions[1].target)
		}
		m.resize(width, 19)
		if width == 34 {
			m.open(m.sessions[0].target)
		}
		if !strings.Contains(m.feed.View(), "reading here") {
			t.Errorf("%d lost place: %s", width, m.feed.View())
		}
	}
}

func TestTUIOpenCodeEarlySteer(t *testing.T) {
	for _, steer := range []string{"clarify", "first"} {
		m := navModel(t)
		m.open(target{"thread", "x"})
		var th core.Thread
		th.ID, th.SessionID, th.Harness = "x", "s", "opencode"
		s := threadSnapshot{thread: th, history: timeline{
			{Kind: "user", Text: "first", ItemID: "u1", SessionID: "s"},
			{Kind: "delta", Text: "reply", ItemID: "m1", SessionID: "s"},
			{Kind: "user", Text: steer, ItemID: "u2", SessionID: "s"},
			{Kind: "delta", Text: "final", ItemID: "m2", SessionID: "s"},
		}}
		s.batch.Events = timeline{
			{Kind: "user", Text: "first", SessionID: "s", RequestID: "q", ClientRequestID: "c1"},
			{Kind: "user", Text: steer, SessionID: "s", RequestID: "q", ClientRequestID: "c2"},
			{Kind: "delta", Text: "reply", SessionID: "s", RequestID: "q", ItemID: "m1"},
			{Kind: "delta", Text: "final", SessionID: "s", RequestID: "q", ItemID: "m2"},
		}
		m.restoreHistory(s)
		if len(m.events) != 0 || len(m.history) != 4 {
			t.Error("unexpected extra messages", m.events)
		}
	}
}

func TestTUIPressEnterDuringHistoryRead(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.SessionID, th.Status = "t", "s", "unloaded"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(target{"thread", "t"})
	m.input.SetValue("next")
	if m.send() != nil {
		t.Fatal("unexpected send")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{thread: th}})
	if !strings.Contains(m.notice, "Press Enter") || m.input.Value() != "next" || m.send() == nil {
		t.Fatal("missed send without feedback")
	}
}

func TestTUICancelledFirstOpenCodeInputs(t *testing.T) {
	m := navModel(t)
	m.open(target{"thread", "a"})
	var th core.Thread
	th.ID, th.SessionID, th.Harness = "a", "s", "opencode"
	s := threadSnapshot{thread: th}
	for i, text := range []string{"first", "repeat", "repeat"} {
		id := string(rune('a' + i))
		s.history = append(s.history, harnesskit.Event{Kind: "user", Text: text, ItemID: id, SessionID: "s"})
		s.batch.Events = append(s.batch.Events, harnesskit.Event{Kind: "user", Text: text, RequestID: id, ClientRequestID: id, SessionID: "s"}, harnesskit.Event{Kind: "done", Status: "cancelled", RequestID: id, SessionID: "s"})
	}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if feed := m.feed.GetContent(); strings.Count(feed, "first") != 1 || strings.Count(feed, "repeat") != 2 {
		t.Fatal(feed)
	}
}

func TestTUIReadableTurnStatus(t *testing.T) {
	for status, want := range map[string]string{"end_turn": "Turn completed", "interrupted": "Turn interrupted", "max_tokens": "Turn reached the token limit"} {
		if got := eventLine(harnesskit.Event{Kind: "done", Status: status}, false, 80); !strings.Contains(got, want) {
			t.Error(got)
		}
	}
}

func TestTUIStartingKeepsDraft(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status, th.RunID = "a", "starting", "r"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{thread: th}})
	if strings.Contains(m.feed.GetContent(), "first message") {
		t.Error("startup painted an empty thread")
	}
	m.input.SetValue("after launch")
	if m.send() != nil || m.input.Value() != "after launch" || !strings.Contains(m.notice, "starting") {
		t.Error("sent while another client was starting the thread", m.notice)
	}
	th.Status = "ready"
	m.replaceRows([]sessionRow{threadRow(th)})
	if m.input.Value() != "after launch" || strings.Contains(m.notice, "starting") {
		t.Error("startup notice did not clear", m.notice)
	}
}

func TestTUIPersistentThreadPrompt(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Agent, th.IterationID, th.SessionID = "persistent", "bot", "old", "session"
	th.Status, th.Harness, th.ExecutionMode = "completed", "opencode", "session"
	var a core.Agent
	a.Name, a.SessionPolicy, a.CurrentThreadID = th.Agent, "persistent", th.ID
	m.sessions = []sessionRow{threadRow(th), {target: target{"agent", "bot"}, settings: a}}
	sel := m.sessions[0].target
	m.open(sel)
	history := threadSnapshot{thread: th, history: timeline{{Kind: "user", Text: "before"}}}
	restore := func() { m.receive(streamUpdate{epoch: m.epoch, data: history}) }
	restore()
	m.input.SetValue("follow up")
	if m.send() == nil || !strings.Contains(m.feed.GetContent(), "follow up") {
		t.Fatal("prompt missing during launch", m.feed.GetContent())
	}
	m.finishSend(sel, "follow up", nil)
	m.open(m.sessions[1].target)
	if strings.Contains(m.feed.GetContent(), "follow up") {
		t.Fatal("prompt in another conversation")
	}
	m.open(sel)
	restore()
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: timeline{{Kind: "delta", Text: "answer", ItemID: "reply"}}}})
	if text := m.feed.GetContent(); strings.Count(text, "follow up") != 1 || strings.Index(text, "follow up") > strings.Index(text, "answer") {
		t.Fatal(text)
	}
	history.thread.IterationID = "new"
	history.history = append(history.history, harnesskit.Event{Kind: "user", Text: "instructions\nfollow up"}, harnesskit.Event{Kind: "message", Text: "answer", ItemID: "reply"})
	restore()
	if text := m.feed.GetContent(); strings.Count(text, "follow up") != 1 || strings.Count(text, "answer") != 1 {
		t.Fatal(text)
	}
	m.input.SetValue("declined")
	m.send()
	m.finishSend(sel, "declined", errors.New("Code: iteration.busy"))
	if strings.Contains(m.feed.GetContent(), "declined") || m.input.Value() != "declined" {
		t.Fatal("rejected prompt should return to editor", m.feed.GetContent())
	}
}

func TestTUIPagedHistory(t *testing.T) {
	var th core.Thread
	th.ID, th.SessionID, th.RunID, th.History = "a", "s", "r", harnesskit.Supported
	older := harnesskit.Event{Kind: "message", ItemID: "old", Text: strings.Repeat("before\n", 50)}
	head := harnesskit.Event{Kind: "message", ItemID: "new", Text: "anchor" + strings.Repeat("\nline", 80)}
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "core.thread.get":
			return th, nil
		case "core.thread.history-page":
			var p map[string]string
			if json.Unmarshal(params, &p) != nil || p["id"] != "a" || p["run_id"] != "r" {
				t.Errorf("wrong scope %s", params)
			}
			if _, ok := p["cursor"]; !ok {
				return map[string]any{"events": timeline{head}, "next": "back"}, nil
			}
			if p["cursor"] != "back" {
				t.Errorf("wrong cursor %s", params)
			}
			return map[string]any{"events": timeline{older, {Kind: "tool", ItemID: "exec", Detail: "$ pwd"}}}, nil
		default:
			return nil, errors.New(method)
		}
	})
	v := threadView{id: "a", client: liveCore(t, &reg).Thread}
	m := navModel(t)
	a := target{"thread", "a"}
	m.open(a)
	s, err := v.snapshot(t.Context(), core.ThreadBatch{RunID: "r", Seq: 2, Events: timeline{older, head}})
	if err != nil {
		t.Fatal(err)
	}
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	if feed := m.feed.GetContent(); !m.feed.AtBottom() || strings.Contains(feed, "before") || strings.Count(feed, "anchor") != 1 {
		t.Fatal("expected only newest page", feed)
	}
	load := pressKey(m, tea.KeyHome, tea.ModCtrl)
	if load == nil || pressKey(m, tea.KeyUp, tea.ModShift) != nil {
		t.Fatal("expected one older read")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{RunID: "r", Seq: 3, Events: timeline{{Kind: "delta", Text: "live now"}}}})
	if !strings.Contains(m.feed.GetContent(), "live now") || m.unread != 1 {
		t.Fatal("live output blocked")
	}
	before := m.feed.View()
	m.update(load())
	if m.feed.View() != before || m.unread != 1 || !strings.Contains(m.feed.GetContent(), "before") || m.cursorRPC.After != 3 {
		t.Fatal("lost anchor, live cursor or unread count", m.feed.View())
	}
	if pressKey(m, tea.KeyHome, tea.ModCtrl) != nil {
		t.Fatal("read beyond last page")
	}
	cached := s
	cached.cached = true
	cached.history = nil
	cached.batch.Events = nil
	m.receive(streamUpdate{epoch: m.epoch, data: cached})
	if pressKey(m, tea.KeyHome, tea.ModCtrl) != nil {
		t.Fatal("reconnect reused a consumed cursor")
	}
	m.open(a)
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	m.feed.GotoTop()
	_, wheel := m.update(tea.MouseWheelMsg{X: m.width - 1, Button: tea.MouseWheelUp})
	if wheel == nil {
		t.Fatal("wheel did not request history")
	}
	late := wheel()
	m.open(target{"thread", "b"})
	m.update(late)
	if strings.Contains(m.feed.GetContent(), "before") {
		t.Fatal("stale page applied")
	}
	s.batch.Events = nil
	s.history = timeline{{Kind: "result", ItemID: "exec", Status: "completed"}, {Kind: "message", Text: "short"}}
	m.open(a)
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	m.feed.GotoBottom()
	short := pressKey(m, tea.KeyPgUp)
	if short == nil {
		t.Fatal("short page cannot scroll")
	}
	m.update(short())
	if len(m.tools) != 1 || m.tools[0].event.Detail != "$ pwd" || m.tools[0].event.Kind != "result" {
		t.Fatal("split tool and result", m.tools)
	}
	if m.feed.AtBottom() || !strings.Contains(m.feed.View(), "before") {
		t.Fatal("short page did not scroll into older history")
	}
}

func TestTUIHistoryLegacyFallback(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(ctx context.Context, method string, params json.RawMessage) (any, error) {
		switch method {
		case "core.thread.get":
			var th core.Thread
			th.SessionID, th.History = "s", harnesskit.Supported
			return th, nil
		case "core.thread.history-page":
			return nil, &rpckit.Error{Code: rpckit.IncompatibleAPI}
		case "core.thread.history":
			return timeline{{Kind: "message", Text: "legacy"}}, nil
		default:
			return nil, errors.New(method)
		}
	})
	v := threadView{id: "a", client: liveCore(t, &reg).Thread}
	s, err := v.snapshot(t.Context(), core.ThreadBatch{})
	if err != nil || len(s.history) != 1 || s.history[0].Text != "legacy" {
		t.Fatal(err, s)
	}
}

func TestTUIInvalidHistoryCursor(t *testing.T) {
	var reg rpckit.Registry
	reg.SetFallback(func(context.Context, string, json.RawMessage) (any, error) {
		return nil, &rpckit.Error{Code: -32602, Message: "Invalid history cursor"}
	})
	var th core.Thread
	th.ID, th.SessionID, th.Status, th.UpdatedAt = "a", "s", "unloaded", time.Now()
	m := navModel(t)
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	s := threadSnapshot{thread: th, history: timeline{{Kind: "message", Text: "cached"}}}
	cursor := "invalid"
	s.older.ctx, s.older.client, s.older.params.Cursor = t.Context(), liveCore(t, &reg).Thread, &cursor
	m.receive(streamUpdate{epoch: m.epoch, data: s})
	m.update(pressKey(m, tea.KeyPgUp)())
	if !strings.Contains(m.View().Content, "F5") || pressKey(m, tea.KeyPgUp) != nil {
		t.Fatal("expected reload for stale cursor", m.View().Content)
	}
	if pressKey(m, tea.KeyF5) == nil || !m.waitingForHistory() {
		t.Fatal("F5 did not request fresh history")
	}
}
