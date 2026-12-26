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
	m.finishSend(m.selected, "continue", err)
	if !strings.HasPrefix(m.notice, "Not sent") || !strings.Contains(m.notice, "Check the provider") ||
		m.sending[m.selected].uncertain || m.input.Value() != "continue" || m.busy {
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
	m.finishSend(m.sessions[0].target, "draft", errors.New("timeout"))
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
	m.sending[m.sessions[0].target] = pendingInput{at: time.Now()}
	m.tab, m.cursor = 2, 1
	m.finishSend(m.sessions[0].target, "sent", nil)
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

func TestTUIIdleSendUsesWatch(t *testing.T) {
	sent := make(chan string, 1)
	cfg := threadRPC(t, threadPreferencesEnv(t), func(method string, params json.RawMessage) (any, error) {
		var in struct {
			Client string `json:"client_request_id"`
		}
		if method != "core.thread.send" || json.Unmarshal(params, &in) != nil {
			t.Errorf("unexpected call %s", method)
		}
		sent <- in.Client
		return in, nil
	})
	m := navModel(t)
	m.config = cfg
	m.opts = options{config: []string{"--access-mode=local", "--listen=" + cfg.Listen}}
	var th core.Thread
	th.ID, th.Harness, th.Status = "abc", "codex", "new"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	m.input.SetValue("first")
	cmd := m.send()
	result := cmd()
	select {
	case id := <-sent:
		if id == "" {
			t.Error("idle message sent without correlation ID")
		}
		m.appendLive(timeline{{Kind: "user", Text: "first", ClientRequestID: id}})
		m.input.SetValue("next draft")
		m.Update(result)
		if len(m.events) != 1 || m.input.Value() != "next draft" {
			t.Fatal(m.events, m.notice)
		}
	default:
		m.Update(result)
		t.Fatal("no request", m.notice)
	}
}

func TestTUIConcurrentThreadsAndReconnect(t *testing.T) {
	m := navModel(t)
	for _, id := range []string{"a", "b"} {
		var th core.Thread
		th.ID, th.Status, th.Harness = id, "new", "opencode"
		m.sessions = append(m.sessions, threadRow(th))
	}
	a, b := m.sessions[0].target, m.sessions[1].target
	m.open(a)
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{}})
	m.input.SetValue("first")
	if m.send() == nil || m.send() != nil {
		t.Fatal("duplicate send")
	}
	if feed := ansi.Strip(m.feed.GetContent()); !strings.Contains(feed, "first") || strings.Contains(feed, "Send your first message") || m.input.Value() != "" {
		t.Error("pending input missing", feed)
	}
	m.open(b)
	m.input.SetValue("second")
	if m.send() == nil {
		t.Error("one slow launch blocked another thread")
	}
	m.finishSend(a, "first", errors.New("Code: thread.busy"))
	if m.activity(m.sessions[1]) != "Sending" {
		t.Error("a changed b")
	}
	m.open(a)
	if m.input.Value() != "first" || strings.Contains(m.feed.GetContent(), "second") {
		t.Fatal("lost draft or crossed threads")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: "Stream disconnected"})
	if !strings.Contains(ansi.Strip(m.View().Content), "Stream disconnected") {
		t.Error("no disconnect notice")
	}
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{}})
	if strings.Contains(ansi.Strip(m.View().Content), "Stream disconnected") {
		t.Error("connection notice persisted in history")
	}
}

func TestTUISearchPaste(t *testing.T) {
	m := navModel(t)
	m.search = true
	m.Update(tea.PasteMsg{Content: "thread query\n"})
	if m.filter != "thread query" || m.input.Value() != "" {
		t.Fatal(m.filter, m.input.Value())
	}
}

func TestTUIReplayedConfirmationClearsUncertainty(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status, th.Harness = "a", "new", "codex"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	m.input.SetValue("first")
	m.send()
	id := m.sending[m.selected].client
	m.finishSend(m.selected, "first", errors.New("connection lost"))
	m.receive(streamUpdate{epoch: m.epoch, data: core.ThreadBatch{Events: timeline{{Kind: "user", ClientRequestID: id, Text: "first"}}}})
	if m.input.Value() != "" || m.sending[m.selected].uncertain || strings.Count(m.feed.GetContent(), "first") != 1 {
		t.Fatal("replayed delivery needs no retry", m.input.Value(), m.feed.GetContent())
	}
}

func TestTUIRejectedMessageDoesNotMergeWithNextDraft(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status, th.Harness = "a", "new", "codex"
	m.replaceRows([]sessionRow{threadRow(th)})
	m.open(m.sessions[0].target)
	m.input.SetValue("first")
	m.send()
	m.input.SetValue("second")
	m.finishSend(m.selected, "first", errors.New("Code: thread.busy"))
	if m.input.Value() != "second" || !strings.Contains(m.liveStatus(m.current(), 80), "Swap drafts") {
		t.Fatal("two independent drafts became a single message", m.input.Value(), m.liveStatus(m.current(), 80))
	}
	m.actions()
	typeKeys(m, "/swap drafts")
	pressKey(m, tea.KeyEnter)
	if m.input.Value() != "first" || m.send() == nil || m.sending[m.selected].text != "first" || m.input.Value() != "second" {
		t.Fatal("retry must send one message and preserve the other", m.input.Value(), m.sending[m.selected])
	}
	id := m.sending[m.selected].client
	m.finishSend(m.selected, "first", errors.New("timeout"))
	if m.input.Value() != "second" || m.send() != nil {
		t.Fatal("unknown delivery should block sending without changing the new draft")
	}
	m.appendLive(timeline{{Kind: "user", ClientRequestID: id, Text: "first"}})
	if m.input.Value() != "second" || len(m.sending) > 0 {
		t.Fatal("late receipt must clear only the correlated draft")
	}
}
