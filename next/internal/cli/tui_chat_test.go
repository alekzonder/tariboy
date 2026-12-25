package cli

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

func TestTUIChatMarkdown(t *testing.T) {
	const input = "## Answer\n- **bold** and *italic* with `a*b`\n```go\n  **literal**\n```\n2 * 3 * 4\n\x1b]52;bad"
	for _, kind := range []string{"delta", "message"} {
		got := eventLine(harnesskit.Event{Kind: kind, Text: input}, false, 80)
		if !strings.Contains(ansi.Strip(got), "Answer\n  • bold and italic with a*b\n      **literal**\n  \n  2 * 3 * 4") || strings.Contains(got, "\x1b]52") {
			t.Fatal(got)
		}
	}
}

func TestTUIChatEvents(t *testing.T) {
	for _, tc := range []struct {
		event harnesskit.Event
		want  string
	}{
		{harnesskit.Event{Kind: "started"}, ""},
		{harnesskit.Event{Kind: "done", Status: "completed"}, "Turn completed"},
		{harnesskit.Event{Kind: "permission", Text: "execute", Choices: []string{"allow", "deny"}}, "Permission requested · execute"},
	} {
		if got := strings.TrimSpace(ansi.Strip(eventLine(tc.event, false, 80))); got != tc.want {
			t.Errorf("got %q want %q", got, tc.want)
		}
	}
}

func TestTUIChatShellPreview(t *testing.T) {
	code := 1
	e := harnesskit.Event{Kind: "result", Command: "/bin/bash -lc 'pwd && printf hello && git status --short'", Status: "failed", ExitCode: &code, ItemID: "call-id"}
	got := ansi.Strip(eventLine(e, false, 40))
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "Ran pwd &&") || !strings.Contains(got, "…") || strings.Contains(got, "bash") || !strings.Contains(got, "failed · exit 1") {
		t.Fatal(got)
	}
	expanded := ansi.Strip(eventLine(e, true, 40))
	if !strings.Contains(strings.ReplaceAll(expanded, "\n       ", ""), "git status --short") || !strings.Contains(expanded, "Output unavailable") || strings.Contains(expanded, e.ItemID) {
		t.Fatal(expanded)
	}
}

func TestTUICommandOutput(t *testing.T) {
	code, duration := 0, int64(21)
	e := harnesskit.Event{Kind: "result", Command: `/bin/bash -lc "printf \"line %s\\n\" {1..25}"`, ItemID: "call-id", RequestID: "turn-id", Status: "completed", ExitCode: &code, DurationMS: &duration, OutputPreview: "first\n…\nlast\x1b]52;bad"}
	for _, expanded := range []bool{false, true} {
		got := ansi.Strip(eventLine(e, expanded, 44))
		first, _, _ := strings.Cut(got, "\n")
		if !strings.Contains(first, "printf") || strings.Contains(first, "exit 0") != expanded || strings.Contains(first, "completed") != expanded || strings.Contains(got, "bash") || strings.Contains(got, "call-id") || strings.Contains(got, "turn-id") {
			t.Fatal(got)
		}
		if strings.Contains(got, "first") != expanded || strings.Contains(got, "last") != expanded || !strings.Contains(got, "21ms") || strings.Contains(got, "\x1b]52") {
			t.Fatal(got)
		}
	}
	m := navModel(t)
	m.open(target{"thread", "abc"})
	m.events = timeline{e}
	m.renderFeed()
	pressKey(m, tea.KeyUp, tea.ModAlt)
	pressKey(m, 'd', tea.ModAlt)
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, e.Command) || !strings.Contains(got, e.ItemID) || !strings.Contains(got, e.RequestID) {
		t.Fatal(got)
	}
}

func TestTUICommandMissingOutput(t *testing.T) {
	code := 0
	e := harnesskit.Event{Kind: "result", Detail: "$ pwd", Status: "completed", ExitCode: &code}
	if got := ansi.Strip(eventLine(e, true, 80)); !strings.Contains(got, "exit 0") || !strings.Contains(got, "Output unavailable") {
		t.Fatal(got)
	}
}

func TestTUIToolDuration(t *testing.T) {
	for ms, want := range map[int64]string{0: "0ms", 999: "999ms", 1000: "1s", 1250: "1.25s", 59999: "59.99s", 60000: "1m 0s", 135000: "2m 15s", 4980000: "1h 23m"} {
		for _, e := range []harnesskit.Event{
			{Kind: "result", Text: "read", Status: "completed", DurationMS: &ms},
			{Kind: "result", Command: "ls", Status: "failed", ExitCode: new(1), DurationMS: &ms},
			{Kind: "result", Command: "ls", Status: "completed", DurationMS: &ms},
		} {
			for _, expanded := range []bool{false, true} {
				got := ansi.Strip(toolLine(e, expanded, 40))
				header, _, _ := strings.Cut(got, "\n")
				if !strings.HasSuffix(header, "· "+want) || strings.Count(got, want) != 1 || ansi.StringWidth(header) > 40 || e.Status == "failed" && !strings.Contains(header, "exit 1") {
					t.Errorf("%dms: %q", ms, got)
				}
			}
		}
	}
}

func TestTUILiveToolTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := navModel(t)
		var th core.Thread
		th.ID, th.Status, th.RequestID = "one", "generating", "req"
		m.sessions = []sessionRow{threadRow(th)}
		m.open(m.sessions[0].target)
		start := harnesskit.Event{Kind: "tool", Text: "read", ItemID: "a", RequestID: "req"}
		m.history = timeline{{Kind: "tool", Text: "old", ItemID: "b"}}
		m.appendLive([]harnesskit.Event{start})
		m.renderFeed()
		time.Sleep(time.Second)
		m.appendLive([]harnesskit.Event{start})
		m.renderFeed()
		time.Sleep(250 * time.Millisecond)
		m.Update(activityTick(time.Now()))
		if got := ansi.Strip(m.feed.View()); strings.Count(got, "· 1.25s") != 1 || strings.Contains(got, "old  tool ·") {
			t.Fatal(got)
		}
		m.appendLive([]harnesskit.Event{{Kind: "result", ItemID: "a", RequestID: "req", Status: "completed", DurationMS: new(int64(45))}})
		m.renderFeed()
		time.Sleep(time.Second)
		if got := ansi.Strip(m.feed.View()); !strings.Contains(got, "completed · 45ms") || strings.Contains(got, "2.25s") {
			t.Fatal(got)
		}
	})
}

func TestTUICollapsedToolOneLine(t *testing.T) {
	long := strings.Repeat("中文\ncommand ", 12)
	for _, e := range []harnesskit.Event{
		{Kind: "result", Command: long, OutputPreview: "first\nsecond", Status: "failed", ExitCode: new(1), DurationMS: new(int64(135000))},
		{Kind: "result", Detail: long, Text: "search", Status: "completed", DurationMS: new(int64(135000))},
	} {
		for _, width := range []int{26, 40, 80} {
			got := ansi.Strip(toolLine(e, false, width))
			if strings.Count(got, "\n") != 1 || ansi.StringWidth(got) > width || !strings.Contains(got, "…") || strings.Contains(got, "first") || !strings.Contains(got, "2m 15s") || e.ExitCode != nil && !strings.Contains(got, "exit 1") {
				t.Errorf("width %d: %q", width, got)
			}
		}
	}
}

func TestTUIToolTimerStops(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "a"})
	start := harnesskit.Event{Kind: "tool", ItemID: "a", Command: "sleep 10"}
	m.iteration.Status = "running"
	m.events = timeline{start}
	m.renderFeed()
	if !strings.Contains(m.feed.View(), "ms") {
		t.Fatal("no live timer")
	}
	m.events = append(m.events, harnesskit.Event{Kind: "done", Status: "cancelled"})
	m.renderFeed()
	if strings.Contains(m.feed.View(), "ms") {
		t.Fatal("timer still active after cancellation")
	}
	m.iteration.Status = "completed"
	m.events = timeline{start}
	m.renderFeed()
	if strings.Contains(m.feed.View(), "ms") {
		t.Fatal("timer active in agent history")
	}
}

func TestTUIToolHistoryRefresh(t *testing.T) {
	m := navModel(t)
	var th core.Thread
	th.ID, th.Status = "x", "ready"
	m.sessions = []sessionRow{threadRow(th)}
	m.open(m.sessions[0].target)
	e := harnesskit.Event{Kind: "result", ItemID: "call", RequestID: "turn", Text: "read", Status: "completed"}
	m.events = timeline{e, {Kind: "tool", ItemID: "stale", RequestID: "previous"}}
	m.events[0].DurationMS = new(int64(1250))
	m.receive(streamUpdate{epoch: m.epoch, data: threadSnapshot{thread: th, history: timeline{e}}})
	if got := ansi.Strip(m.feed.View()); !strings.Contains(got, "1.25s") || len(m.clock.tools) > 0 {
		t.Fatal(got)
	}
}

func TestTUIAgentToolResult(t *testing.T) {
	m := navModel(t)
	m.open(target{"agent", "a"})
	m.iteration.ID = "it"
	e := harnesskit.Event{Kind: "result", ItemID: "a", Status: "completed", Command: "pwd"}
	m.events = timeline{e}
	m.events[0].DurationMS = new(int64(300))
	m.receive(streamUpdate{epoch: m.epoch, data: agentView{it: core.Iteration{ID: "it", Status: "completed"}, events: timeline{e}}})
	if got := ansi.Strip(m.feed.View()); !strings.Contains(got, "300ms") {
		t.Fatal(got)
	}
}
