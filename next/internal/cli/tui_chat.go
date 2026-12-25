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

func toolRunning(e harnesskit.Event) bool {
	if e.Kind != "tool" || e.ExitCode != nil {
		return false
	}
	switch e.Status {
	case "", "inProgress", "in_progress", "pending":
		return true
	}
	return false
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
		if toolRunning(e) {
			verb = "Running"
		}
		line = arrow + icon + " " + commandPreview(e.Command, verb, status, width, expanded)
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

func toolDuration(ms int64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%dms", ms)
	case ms < 60000:
		return strconv.FormatFloat(float64(ms/10)/100, 'f', -1, 64) + "s"
	case ms < 3600000:
		return fmt.Sprintf("%dm %ds", ms/60000, ms/1000%60)
	default:
		return fmt.Sprintf("%dh %dm", ms/3600000, ms/60000%60)
	}
}

func toolStatus(e harnesskit.Event, expanded bool, width int) string {
	duration := ""
	if e.DurationMS != nil {
		duration = " · " + toolDuration(*e.DurationMS)
	}
	if e.Command != "" && (toolRunning(e) || !expanded && e.Status == "completed" && !toolFailed(e)) {
		return strings.TrimSpace(duration)
	}
	status := cmp.Or(e.Status, e.Kind)
	if e.ExitCode != nil {
		exit := fmt.Sprintf("exit %d", *e.ExitCode)
		status += " · " + exit
		if width-ansi.StringWidth(status+duration) < 19 {
			status = exit
		}
	}
	return short(status, width-10-ansi.StringWidth(duration)) + duration
}

func outputLine(e harnesskit.Event, width int) string {
	title := "Output"
	text := ""
	switch {
	case e.OutputPreview != "":
		out := ansi.Hardwrap(safeText(e.OutputPreview), max(1, width-7), true)
		text = "       " + strings.ReplaceAll(out, "\n", "\n       ") + "\n"
	case toolRunning(e):
		title += " pending"
	default:
		title += " unavailable"
	}
	return muted.Render("       "+title) + "\n" + text
}

func commandPreview(command, verb, status string, width int, expanded bool) string {
	if parts := shellWrapper.FindStringSubmatch(command); parts != nil {
		if parts[1] != "" {
			command = parts[1]
		} else if unquoted, err := strconv.Unquote(parts[2]); err == nil {
			command = unquoted
		}
	}
	room := max(1, width-7)
	if !expanded {
		text := strings.ReplaceAll(command, "\n", " ↵ ")
		space := width - 6
		if status != "" {
			space -= 2 + ansi.StringWidth(status)
		}
		if space > len(verb)+1 {
			text = verb + " " + text
		}
		return strings.TrimRight(short(text, space)+"  "+status, " ") + "\n"
	}
	text := "$ " + safeText(command)
	first, rest, more := strings.Cut(text, "\n")
	sep := "  "
	if room-len(verb)-ansi.StringWidth(status) < 10 {
		sep = " "
	}
	head := ansi.Truncate(first, max(1, room-len(verb)-len(sep)-ansi.StringWidth(status)), "")
	if len(head) < len(first) {
		if i := strings.LastIndexByte(head, ' '); i > 1 {
			head = head[:i]
		}
		rest = strings.TrimPrefix(text[len(head):], " ")
		more = true
	}
	line := strings.TrimRight(verb+" "+head+sep+status, " ") + "\n"
	if more {
		rest = strings.ReplaceAll(ansi.Hardwrap(rest, room, true), "\n", "\n       ")
		line += "       " + rest + "\n"
	}
	return line
}
