package harnesskit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestHistoryPageReplay(t *testing.T) {
	events := make([]Event, 102)
	for i := range events {
		events[i] = Event{SessionID: "s", Text: strconv.Itoa(i)}
	}
	p, err := PageHistory(events, "")
	if err != nil || len(p.Events) != 50 || p.Events[0].Text != "52" || p.Events[49].Text != "101" || p.Next == "" {
		t.Fatal(p, err)
	}
	events = append(events, Event{Text: "102"})
	q, err := PageHistory(events, p.Next)
	if err != nil || len(q.Events) != 50 || q.Events[0].Text != "2" || q.Next == "" {
		t.Fatal(q, err)
	}
	last, err := PageHistory(events, q.Next)
	if err != nil || len(last.Events) != 2 || last.Events[1].Text != "1" || last.Next != "" {
		t.Fatal(last, err)
	}
	events[0].Text = "changed"
	for _, cursor := range []string{p.Next, "bogus", strings.Repeat("x", 8193)} {
		if _, err := PageHistory(events, cursor); err != ErrInvalid {
			t.Fatal(err)
		}
	}
	e := Event{Text: strings.Repeat("<", 100000)}
	if p, err := PageHistory([]Event{e, e}, ""); err != nil || len(p.Events) != 1 || p.Next == "" {
		t.Fatal(len(p.Events), err)
	}
	e.Text += e.Text
	if _, err := PageHistory([]Event{e}, ""); err == nil {
		t.Fatal("oversized event accepted")
	}
}

func TestHistoryPageClaude(t *testing.T) {
	c := fake(t, "claude")
	c.SessionID = "01234567-89ab-4cde-8123-456789abcdef"
	c.Env = append(c.Env, "HOME="+c.CWD, "CLAUDE_CONFIG_DIR="+c.CWD)
	dir := claudeDir(c)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, c.SessionID+".jsonl")
	row := func(start, n int) string {
		var content []object
		for i := range n {
			content = append(content, object{"type": "text", "text": strconv.Itoa(start + i)})
		}
		b, _ := json.Marshal(object{"sessionId": c.SessionID, "type": "assistant", "message": object{"content": content}, "padding": strings.Repeat("x", 70000)})
		return string(b)
	}
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data := row(0, 2) + "\n" + row(2, 51) + "\n" + row(53, 1)
	write(data)
	p, _, err := c.ReadHistoryPage(t.Context(), "")
	if err != nil || len(p.Events) != 50 || p.Events[0].Text != "4" || p.Events[49].Text != "53" || p.Next == "" {
		t.Fatal(p, err)
	}
	write(data + "\n" + row(54, 1) + "\n")
	q, _, err := c.ReadHistoryPage(t.Context(), p.Next)
	if err != nil || len(q.Events) != 4 || q.Events[0].Text != "0" || q.Events[3].Text != "3" || q.Next != "" {
		t.Fatal(q, err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	write(data)
	if _, _, err := c.ReadHistoryPage(t.Context(), p.Next); err != ErrInvalid {
		t.Fatal("replaced file", err)
	}
	p, _, err = c.ReadHistoryPage(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	write(strings.Replace(data, `"text":"2"`, `"text":"9"`, 1))
	if _, _, err := c.ReadHistoryPage(t.Context(), p.Next); err != ErrInvalid {
		t.Fatal(err)
	}
}

func TestHistoryPageCodex(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "READ_ONLY=1", "CODEX_TURNS=pages")
	p, _, err := c.ReadHistoryPage(t.Context(), "")
	if err != nil || len(p.Events) != 50 || p.Events[0].Text != "3" || p.Events[49].Text != "52" || p.Next == "" {
		t.Fatal(p, err)
	}
	c.Env = append(c.Env, "APPEND=1")
	var events []Event
	for cursor := p.Next; cursor != ""; {
		q, _, err := c.ReadHistoryPage(t.Context(), cursor)
		if err != nil || len(q.Events) == 0 || len(events) > 3 {
			t.Fatal(q, err)
		}
		events = append(q.Events, events...)
		cursor = q.Next
	}
	if len(events) != 3 || events[0].Text != "0" || events[1].Text != "1" || events[2].Text != "2" {
		t.Fatal(events)
	}
	c.Env = append(c.Env, "CHANGED=1")
	if _, _, err := c.ReadHistoryPage(t.Context(), p.Next); err != ErrInvalid {
		t.Fatal(err)
	}
}

func historyTurns(params object) object {
	turn := func(id string, first, count int) object {
		var items []object
		for i := range count {
			items = append(items, object{"type": "agentMessage", "text": strconv.Itoa(first + i)})
		}
		return object{"id": id, "items": items}
	}
	if params["cursor"] == "older" {
		return object{"data": []object{turn("first", 0, 1)}}
	}
	if os.Getenv("SHORT") != "" {
		return object{"data": []object{turn("second", 1, 1)}, "nextCursor": "older"}
	}
	first := 1
	if os.Getenv("CHANGED") != "" {
		first = 0
	}
	rows := []object{turn("last", 52, 1), turn("split", first, 51)}
	if os.Getenv("APPEND") != "" {
		rows = append([]object{turn("added", 53, 1)}, rows...)
	}
	return object{"data": rows, "nextCursor": "older"}
}

func TestHistoryPageCodexBatch(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "READ_ONLY=1", "CODEX_TURNS=pages", "SHORT=1")
	p, _, err := c.ReadHistoryPage(t.Context(), "")
	if err != nil || len(p.Events) != 1 || p.Events[0].Text != "1" || p.Next == "" {
		t.Fatal(p, err)
	}
	q, _, err := c.ReadHistoryPage(t.Context(), p.Next)
	if err != nil || len(q.Events) != 1 || q.Events[0].Text != "0" || q.Next != "" {
		t.Fatal(q, err)
	}
	c.SessionID = "other"
	if _, _, err := c.ReadHistoryPage(t.Context(), p.Next); err != ErrInvalid {
		t.Fatal(err)
	}
}

func TestHistoryPageCodexLegacy(t *testing.T) {
	c := fake(t, "codex")
	c.SessionID = "native"
	c.Env = append(c.Env, "READ_ONLY=1", "LEGACY_LIST=1")
	p, _, err := c.ReadHistoryPage(t.Context(), "")
	if err != nil || len(p.Events) != 50 || p.Next == "" {
		t.Fatal(p, err)
	}
	q, _, err := c.ReadHistoryPage(t.Context(), p.Next)
	if err != nil || len(q.Events) != 1 || q.Next != "" {
		t.Fatal(q, err)
	}
}

func TestHistoryPageActive(t *testing.T) {
	for _, name := range []string{"opencode", "codex"} {
		c := fake(t, name)
		s, err := Open(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.HistoryPage(t.Context(), "")
		s.Close()
		if err != nil || len(p.Events) != 1 || p.Events[0].Text != "history" || p.Next != "" {
			t.Fatal(p, err)
		}
	}
}
