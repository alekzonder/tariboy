package cli

import (
	"cmp"
	"slices"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

type timeline []harnesskit.Event

func (l *timeline) add(events []harnesskit.Event) {
	l.appendEvents(events)
	l.trim()
}

func (l *timeline) trim() int {
	// Keep live rendering bounded. Explicit history remains complete.
	size := 0
	for i := len(*l) - 1; i >= 0; i-- {
		e := (*l)[i]
		size += len(e.Text) + len(e.Detail) + len(e.Command) + len(e.OutputPreview) + len(e.Call) + len(e.ItemID) + len(e.RequestID) + len(e.Status) + 128
		if size > 192<<10 && i < len(*l)-1 {
			*l = slices.Delete(*l, 0, i)
			(*l)[0] = harnesskit.Event{Kind: "notice", Text: "Earlier events omitted · F2 for history"}
			return i + 1
		}
	}
	return 0
}

func (l *timeline) appendEvents(events []harnesskit.Event) {
	for _, e := range events {
		rows := *l
		if e.Kind == "delta" && len(rows) > 0 {
			last := &rows[len(rows)-1]
			if last.Kind == e.Kind && last.RequestID == e.RequestID && last.ItemID == e.ItemID && len(last.Text) < 64<<10 {
				last.Text += e.Text
				continue
			}
		}
		if (e.Kind == "tool" || e.Kind == "result") && e.ItemID != "" && rows.mergeTool(e) {
			continue
		}
		*l = append(rows, e)
	}
}

func (l timeline) mergeTool(e harnesskit.Event) bool {
	for i := len(l) - 1; i >= 0; i-- {
		old := &l[i]
		if old.Kind == "tool" && old.ItemID == e.ItemID && old.RequestID == e.RequestID && old.SessionID == e.SessionID {
			e.Text = cmp.Or(e.Text, old.Text)
			e.Detail = cmp.Or(e.Detail, old.Detail)
			e.Call = cmp.Or(e.Call, old.Call)
			e.Command = cmp.Or(e.Command, old.Command)
			e.OutputPreview = cmp.Or(e.OutputPreview, old.OutputPreview)
			if e.DurationMS == nil {
				e.DurationMS = old.DurationMS
			}
			if e.ExitCode == nil {
				e.ExitCode = old.ExitCode
			}
			if e.Kind == "tool" {
				e.Status = cmp.Or(e.Status, old.Status)
			}
			*old = e
			return true
		}
	}
	return false
}
