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

var (
	heading      = regexp.MustCompile("^#{1,6} +")
	inlineMarkup = regexp.MustCompile("`[^`]+`|" + `\*\*[^*]+\*\*|\*[^*\s]([^*]*[^*\s])?\*`)
	shellWrapper = regexp.MustCompile(`^(?:/[^ ]*/)?(?:ba|z|da)?sh -l?c (?:'([^']+)'|("(?:[^"\\]|\\.)*"))$`)
)

func chatMarkdown(text string) string {
	var lines []string
	code := false
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") && (!code || trimmed == "```") {
			code = !code
			continue
		}
		if code {
			lines = append(lines, mint.Render("  "+line))
			continue
		}
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
			line = strings.Replace(line, trimmed[:2], "• ", 1)
		}
		title := heading.MatchString(line)
		if title {
			line = heading.ReplaceAllString(line, "")
		}
		line = inlineMarkup.ReplaceAllStringFunc(line, func(s string) string {
			if s[0] == '`' {
				return mint.Render(s[1 : len(s)-1])
			}
			if strings.HasPrefix(s, "**") {
				return violet.Bold(true).Render(s[2 : len(s)-2])
			}
			return violet.Italic(true).Render(s[1 : len(s)-1])
		})
		if title {
			line = violet.Bold(true).Render(line)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func toolFailed(e harnesskit.Event) bool {
	return e.Status == "failed" || (e.ExitCode != nil && *e.ExitCode != 0)
}

func toolLine(e harnesskit.Event, expanded bool, width int) string {
	status := safeText(cmp.Or(e.Status, e.Kind))
	failed := toolFailed(e)
	icon := mint.Render("✓")
	if failed || status == "declined" {
		icon = amber.Render("×")
	} else if e.Kind == "tool" && status != "completed" {
		icon = violet.Render("·")
	}
	if e.ExitCode != nil {
		exit := fmt.Sprintf("exit %d", *e.ExitCode)
		status += " · " + exit
		if width-9-ansi.StringWidth(status) < 10 {
			status = exit
		}
	}
	arrow := "  ▸ "
	if expanded {
		arrow = "  ▾ "
	}
	line := arrow + icon + "  "
	if e.Command != "" {
		line += commandPreview(e.Command, status, width, expanded)
	} else {
		label := cmp.Or(e.Text, "Tool")
		if !expanded {
			label = cmp.Or(e.Detail, label)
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

func commandPreview(command, status string, width int, expanded bool) string {
	if parts := shellWrapper.FindStringSubmatch(command); parts != nil {
		if parts[1] != "" {
			command = parts[1]
		} else if unquoted, err := strconv.Unquote(parts[2]); err == nil {
			command = unquoted
		}
	}
	room := max(1, width-7)
	text := "$ " + safeText(command)
	if !expanded {
		text = strings.ReplaceAll(text, "\n", " ↵ ")
	}
	first, rest, more := strings.Cut(text, "\n")
	head := ansi.Truncate(first, max(1, room-2-ansi.StringWidth(status)), "")
	if len(head) < len(first) {
		if i := strings.LastIndexByte(head, ' '); i > 1 {
			head = head[:i]
		}
		rest = strings.TrimPrefix(text[len(head):], " ")
		more = true
	}
	line := head + "  " + status + "\n"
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
