package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIActivity(t *testing.T) {
	m := navModel(t)
	m.Init()
	if !strings.Contains(ansi.Strip(m.View().Content), "Loading sessions") {
		t.Error("no list loader")
	}
	var th core.Thread
	th.ID, th.Status, th.RunID, th.RequestID = "one", "generating", "r", "t"
	m.Update(listUpdate{epoch: m.listEpoch, data: []sessionRow{threadRow(th)}})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	view := func() string { return ansi.Strip(m.View().Content) }
	if !strings.Contains(view(), "Working (0s • esc to interrupt)") {
		t.Error(view())
	}
	start := m.clock.work[m.selected]
	start.at = time.Now().Add(-12 * time.Second)
	m.clock.work[m.selected] = start
	m.Update(activityTick(time.Now()))
	if !strings.Contains(view(), "Working (12s") || !m.clock.pending {
		t.Fatal(view())
	}
	th.Status = "permission"
	th.Permissions = []harnesskit.Event{{PermissionID: "request", Command: "ls -l", Choices: []string{"allow", "deny"}}}
	m.Update(listUpdate{epoch: m.listEpoch, data: []sessionRow{threadRow(th)}})
	if !strings.Contains(view(), "ls -l") || strings.Contains(view(), "esc to interrupt") {
		t.Fatal(view())
	}
	m.click(2, feedTop+m.feed.Height())
	if m.top() == nil || !strings.Contains(m.top().title, "Permission") {
		t.Error("click did not open the pending approval")
	}
}

func TestTUIIdleTick(t *testing.T) {
	m := navModel(t)
	m.Init()
	m.Update(listUpdate{epoch: m.listEpoch, data: []sessionRow{}})
	_, cmd := m.Update(activityTick(time.Now()))
	if m.clock.pending || cmd != nil {
		t.Fatal("idle clock still running")
	}
}

func TestTUIProxyRejectionKeepsDraftReady(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.SessionID, th.Harness = "abc", "native", "opencode"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.input.SetValue("continue")
	err := execution(options{}, &rpckit.Error{Code: -32000, Data: json.RawMessage(
		`{"error":{"code":"proxy.route","message":"opencode session: cannot verify proxy route","hint":"Check the provider"}}`)})
	m.finishSend(m.selected, "continue", err, true)
	if !strings.HasPrefix(m.notice, "Not sent") || !strings.Contains(m.notice, "Check the provider") ||
		m.uncertain[m.selected] || m.input.Value() != "continue" || m.busy {
		t.Fatal(m.notice, m.input.Value())
	}
}

func TestTUIDeliveryWarning(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status = "abc", "new"
	m.sessions = []sessionRow{threadRow(th)}
	th.ID = "other"
	m.sessions = append(m.sessions, threadRow(th))
	m.open(m.sessions[0].target)
	m.input.SetValue("draft")
	m.send()
	m.open(m.sessions[1].target)
	m.input.SetValue("later")
	m.finishSend(m.sessions[0].target, "draft", errors.New("timeout"), true)
	if m.input.Value() != "later" || m.activity(m.sessions[0]) != "Delivery unknown" {
		t.Fatal(m.notice, m.activity(m.sessions[0]))
	}
	m.open(m.sessions[0].target)
	if m.send() != nil || m.input.Value() != "draft" {
		t.Fatal("retried uncertain send")
	}
	if view := ansi.Strip(m.View().Content); strings.Contains(view, "Enter Send") || !strings.Contains(view, "F2 Actions") || !strings.Contains(view, "F5 Reload") || !strings.Contains(view, "Draft kept") {
		t.Fatal(view)
	}
	m.actions()
	typeKeys(m, "/dismiss delivery")
	pressKey(m, tea.KeyEnter)
	if m.activity(m.sessions[0]) != "Idle" || m.input.Value() != "draft" || m.busy {
		t.Fatal("dismissal changed draft or sent")
	}
}

func TestTUIFilteredDelivery(t *testing.T) {
	m := navModel(t)
	m.sessions = []sessionRow{
		{target: target{"thread", "sender"}, status: "Idle"},
		{target: target{"agent", "running"}, status: "Working"},
	}
	m.sending = m.sessions[0].target
	m.tab, m.cursor = 2, 1
	m.finishSend(m.sending, "sent", nil, true)
	if m.cursor != 0 {
		t.Fatal("focus moved off the working agent")
	}
	pressKey(m, tea.KeyDown, tea.ModShift)
}

func TestTUIEmptyOffline(t *testing.T) {
	m := navModel(t)
	m.receiveLists(listUpdate{data: errors.New("offline")})
	for _, width := range []int{120, 30} {
		m.resize(width, 14)
		v := ansi.Strip(m.View().Content)
		if !strings.Contains(v, "F5 Retry") || strings.Contains(v, "No sessions") || strings.Contains(v, "Start a conversation") {
			t.Fatal(v)
		}
	}
	m.receiveLists(listUpdate{data: []sessionRow{}})
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "F3 Thread") || strings.Contains(v, "F5 Retry") {
		t.Fatal(v)
	}
}
