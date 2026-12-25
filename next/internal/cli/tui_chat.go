package cli

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

var shellWrapper = regexp.MustCompile(`^(?:/[^ ]*/)?(?:ba|z|da)?sh -l?c (?:'([^']+)'|("(?:[^"\\]|\\.)*"))$`)

func toolFailed(e harnesskit.Event) bool {
	return e.Status == "failed" || (e.ExitCode != nil && *e.ExitCode != 0)
}

func toolLine(e harnesskit.Event, expanded bool, width int) string {
	failed := toolFailed(e)
	icon := mint.Render("✓")
	if failed || e.Status == "declined" {
		icon = amber.Render("×")
	} else if e.Kind == "tool" && e.Status != "completed" {
		icon = violet.Render("·")
	}
	status := toolStatus(e, expanded, width)
	arrow := "  ▸ "
	if expanded {
		arrow = "  ▾ "
	}
	line := arrow + icon + "  "
	if e.Command != "" {
		verb := "Ran"
		if e.Kind == "tool" && !failed && e.Status != "completed" {
			verb = "Running"
		}
		line = arrow + icon + " " + verb + " " + commandPreview(e.Command, status, width, len(verb), expanded)
		if !expanded && e.OutputPreview != "" {
			first, _, _ := strings.Cut(e.OutputPreview, "\n")
			line += muted.Render("    └ "+short(first, width-6)) + "\n"
		}
	} else {
		label := cmp.Or(e.Text, "Tool")
		if !expanded {
			label = cmp.Or(e.Detail, label)
			if e.Text == "read" || e.Text == "search" {
				label = "Explored " + label
			}
		}
		line += short(label, width-9-ansi.StringWidth(status)) + "  " + status + "\n"
		if expanded {
			line += "       " + safeText(cmp.Or(e.Call, e.Detail, "No command or target available")) + "\n"
		}
	}
	if expanded && (e.Command != "" || e.Text == "commandExecution" || e.OutputPreview != "" || e.ExitCode != nil) {
		line += outputLine(e, width)
	}
	return line
}

func toolStatus(e harnesskit.Event, expanded bool, width int) string {
	if e.Command != "" && !expanded && e.Status == "completed" && !toolFailed(e) {
		if e.DurationMS != nil {
			return fmt.Sprintf("· %dms", *e.DurationMS)
		}
		return ""
	}
	status := safeText(cmp.Or(e.Status, e.Kind))
	if e.ExitCode != nil {
		exit := fmt.Sprintf("exit %d", *e.ExitCode)
		status += " · " + exit
		if width-9-ansi.StringWidth(status) < 10 {
			return exit
		}
	}
	return status
}

func outputLine(e harnesskit.Event, width int) string {
	title := "Output"
	text := ""
	switch {
	case e.OutputPreview != "":
		out := ansi.Hardwrap(safeText(e.OutputPreview), max(1, width-7), true)
		text = "       " + strings.ReplaceAll(out, "\n", "\n       ") + "\n"
	case e.Kind == "tool" && e.ExitCode == nil && (e.Status == "" || e.Status == "inProgress"):
		title += " pending"
	default:
		title += " unavailable"
	}
	if e.DurationMS != nil {
		title += fmt.Sprintf(" · %dms", *e.DurationMS)
	}
	return muted.Render("       "+title) + "\n" + text
}

func commandPreview(command, status string, width, verbWidth int, expanded bool) string {
	if parts := shellWrapper.FindStringSubmatch(command); parts != nil {
		if parts[1] != "" {
			command = parts[1]
		} else if unquoted, err := strconv.Unquote(parts[2]); err == nil {
			command = unquoted
		}
	}
	room := max(1, width-7)
	text := safeText(command)
	if expanded {
		text = "$ " + text
	} else {
		text = strings.ReplaceAll(text, "\n", " ↵ ")
	}
	first, rest, more := strings.Cut(text, "\n")
	head := ansi.Truncate(first, max(1, room-verbWidth-2-ansi.StringWidth(status)), "")
	if len(head) < len(first) {
		if i := strings.LastIndexByte(head, ' '); i > 1 {
			head = head[:i]
		}
		rest = strings.TrimPrefix(text[len(head):], " ")
		more = true
	}
	line := strings.TrimRight(head+"  "+status, " ") + "\n"
	if more {
		if expanded {
			rest = strings.ReplaceAll(ansi.Hardwrap(rest, room, true), "\n", "\n       ")
		} else {
			rest = short(rest, room)
		}
		line += "       " + rest + "\n"
	}
	return line
}
