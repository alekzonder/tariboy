package cli

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/charmbracelet/x/ansi"
)

var (
	heading      = regexp.MustCompile("^#{1,6} +")
	inlineMarkup = regexp.MustCompile("`[^`]+`|" + `\*\*[^*]+\*\*|\*[^*\s]([^*]*[^*\s])?\*`)
	shellWrapper = regexp.MustCompile(`^(?:/[^ ]*/)?(?:ba|z|da)?sh -l?c (?:'([^']+)'|"([^"]+)")$`)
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
		status += fmt.Sprintf(" · exit %d", *e.ExitCode)
	}
	room := width - 9 - ansi.StringWidth(status)
	label := cmp.Or(e.Text, "Tool")
	if !expanded {
		preview := short(cmp.Or(e.Detail, label), room)
		if e.Command != "" {
			preview = commandPreview(e.Command, status, width)
		}
		return "  ▸ " + icon + "  " + preview + "  " + status + "\n"
	}
	detail := safeText(cmp.Or(e.Call, e.Detail, "No command or target available"))
	if e.Command != "" {
		label = "Command"
		detail = ansi.Hardwrap("$ "+safeText(e.Command), max(1, width-7), true)
		detail = strings.ReplaceAll(detail, "\n", "\n       ")
	}
	line := "  ▾ " + icon + "  " + short(label, room) + "  " + status + "\n       " + detail + "\n"
	if failed {
		line += muted.Render("       Output unavailable") + "\n"
	}
	if e.ItemID != "" {
		line += muted.Render("       Item  "+safeText(e.ItemID)) + "\n"
	}
	if e.RequestID != "" {
		line += muted.Render("       Turn  "+safeText(e.RequestID)) + "\n"
	}
	return line
}
