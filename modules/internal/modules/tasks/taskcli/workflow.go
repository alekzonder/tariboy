package taskcli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/alekzonder/tariboy/internal/modules/tasks/taskwire"
)

// previewRunes caps the one-line artifact preview of "workflow get".
const previewRunes = 120

// isTerminal reports whether r is an interactive terminal; a read from one
// would block until the user types. Tests replace it.
var isTerminal = func(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// resolveTextInput reads the text of "artifacts set", "comment" and "ask"
// from --file or stdin when the command line gave none.
func resolveTextInput(parsed *request, stderr io.Writer) int {
	switch parsed.action {
	case "artifact_set":
		return resolveArtifactValue(parsed, stderr)
	case "comment":
		return resolveBody(parsed, parsed.input.(*taskwire.CommentRequest).File, "tasks comment", "TEXT", "comment text is required", stderr)
	case "ask":
		return resolveBody(parsed, parsed.input.(*taskwire.AskRequest).File, "tasks ask", "the question", "principal and question are required", stderr)
	}
	return 0
}

// resolveArtifactValue fills the value of "artifacts set" from --file or from
// stdin when no VALUE argument was given. The value is stored as read, trailing
// newline included. At most maxArtifactInput bytes are read, so an oversize
// value is refused by the daemon rather than cut short here.
func resolveArtifactValue(parsed *request, stderr io.Writer) int {
	if _, given := parsed.payload["value"]; given {
		return 0
	}
	path := parsed.input.(*taskwire.ArtifactSetRequest).File
	value, ok := readInput(path, "tasks artifacts set", "pass VALUE, --file PATH, or pipe the value on stdin", "artifacts", stderr)
	if !ok {
		return 2
	}
	parsed.payload["value"] = value
	return 0
}

// resolveBody fills the body of "comment" or "ask" from --file or stdin when
// no text was given, trimmed like --body. Text over 64 KiB is refused here,
// never cut short.
func resolveBody(parsed *request, path, command, argument, required string, stderr io.Writer) int {
	if body, _ := parsed.payload["body"].(string); body != "" {
		return 0
	}
	body, ok := readInput(path, command, "pass "+argument+", --file PATH, or pipe the text on stdin", "comments", stderr)
	if !ok {
		return 2
	}
	if len(body) >= maxArtifactInput {
		fmt.Fprintf(stderr, "%s: the text is larger than 64 KiB\n", command)
		return 2
	}
	if body = strings.TrimSpace(body); body == "" {
		fmt.Fprintf(stderr, "%s: %s\n", command, required)
		return 2
	}
	parsed.payload["body"] = body
	return 0
}

// readInput reads text from the file at path, or from stdin when path is
// empty. It refuses a terminal stdin with hint rather than wait for typing.
func readInput(path, command, hint, noun string, stderr io.Writer) (string, bool) {
	if path == "" {
		if isTerminal(stdin) {
			fmt.Fprintf(stderr, "%s: %s\n", command, hint)
			return "", false
		}
		return readText(stdin, "stdin", command, noun, stderr)
	}
	file, err := os.Open(path)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return "", false
	}
	defer file.Close()
	return readText(file, path, command, noun, stderr)
}

// readText reads at most maxArtifactInput bytes of UTF-8 text from source, so
// an oversize value is refused by the daemon rather than cut short here. It
// prints a usage error naming command and reports false when the read fails or
// the text is not UTF-8. noun names what holds only text.
func readText(source io.Reader, name, command, noun string, stderr io.Writer) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(source, maxArtifactInput))
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		return "", false
	}
	if !utf8.Valid(raw) {
		fmt.Fprintf(stderr, "%s: %s is not valid UTF-8 text; %s hold text only\n", command, name, noun)
		return "", false
	}
	return string(raw), true
}

// secretSetPositionals is "queue secret set QUEUE KEY".
const secretSetPositionals = 2

// resolveQueueSecretValue completes "queue secret set QUEUE KEY" and "queue
// env set QUEUE KEY" when no --value is given by reading the value from stdin
// and adding it to args, which stay in this process. One trailing newline is
// stripped, because a token piped in almost always carries one. A secret value
// is never accepted as a positional argument, so it cannot land in a shell
// history by accident; a plain env value is not secret and may be the third
// positional argument. Other commands pass through unchanged.
func resolveQueueSecretValue(args []string, stderr io.Writer) ([]string, int) {
	if len(args) < 3 || args[0] != "queue" || (args[1] != "secret" && args[1] != "env") || args[2] != "set" {
		return args, 0
	}
	command := "tasks queue " + args[1] + " set"
	positionals, valueAt := 0, -1
	for i := 3; i < len(args); i++ {
		switch {
		case args[i] == "--value" || strings.HasPrefix(args[i], "--value="):
			return args, 0
		case args[i] == "--json":
		case strings.HasPrefix(args[i], "-"):
		default:
			if positionals++; positionals == secretSetPositionals+1 {
				valueAt = i
			}
		}
	}
	if args[1] == "env" && positionals == secretSetPositionals+1 {
		resolved := append(append([]string{}, args[:valueAt]...), args[valueAt+1:]...)
		return append(resolved, "--value", args[valueAt]), 0
	}
	if positionals > secretSetPositionals {
		fmt.Fprintln(stderr, command+": pass the value with --value or on stdin, not as an argument")
		return nil, 2
	}
	if positionals < secretSetPositionals {
		return args, 0 // the command reports the missing QUEUE or KEY
	}
	if isTerminal(stdin) {
		fmt.Fprintln(stderr, command+": pass --value VALUE or pipe the value on stdin")
		return nil, 2
	}
	value, ok := readText(stdin, "stdin", command, "values", stderr)
	if !ok {
		return nil, 2
	}
	if strings.HasSuffix(value, "\r\n") {
		value = strings.TrimSuffix(value, "\r\n")
	} else {
		value = strings.TrimSuffix(value, "\n")
	}
	if value == "" {
		fmt.Fprintln(stderr, command+": the value is empty; pass --value VALUE or pipe it on stdin")
		return nil, 2
	}
	return append(append([]string{}, args...), "--value", value), 0
}

// printWorkflowManagedHint explains a workflow_managed refusal: the workflow
// status, the outcomes it offers, and the exact advance command.
func (parsed request) printWorkflowManagedHint(code string, details map[string]any, stderr io.Writer) {
	if code != "workflow_managed" {
		return
	}
	key, _ := parsed.payload["key"].(string)
	if key == "" {
		key = "KEY"
	}
	var outcomes []string
	if list, ok := details["outcomes"].([]any); ok {
		for _, item := range list {
			if name, ok := item.(string); ok {
				outcomes = append(outcomes, fmt.Sprintf("%q", name))
			}
		}
	}
	status, _ := details["status"].(string)
	fmt.Fprintf(stderr, "hint: %s is in workflow status %q; its workflow decides what happens next.\n", key, status)
	if len(outcomes) > 0 {
		fmt.Fprintf(stderr, "hint: available outcomes: %s\n", strings.Join(outcomes, ", "))
	} else {
		fmt.Fprintln(stderr, "hint: this status offers no outcomes")
	}
	fmt.Fprintf(stderr, "hint: %s\n", advanceCommand(parsed.prog, key, status))
}

// advanceCommand is the advance command line for key in status, with --from so
// a retry cannot apply twice. A status that is not a plain identifier is left
// out rather than printed to the terminal.
// describedChecks names an outcome's checks by path, each followed by its
// description in parentheses when the view carries one.
func describedChecks(outcome outcomeView) []string {
	out := make([]string, 0, len(outcome.Checks))
	for i, script := range outcome.Checks {
		if i < len(outcome.CheckDetails) && outcome.CheckDetails[i].Description != "" {
			out = append(out, script+" ("+strings.Join(strings.Fields(outcome.CheckDetails[i].Description), " ")+")")
			continue
		}
		out = append(out, script)
	}
	return out
}

func advanceCommand(prog, key, status string) string {
	if status == "" || strings.IndexFunc(status, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) >= 0 {
		return prog + " advance " + key + " --outcome <name>"
	}
	return prog + " advance " + key + " --from " + status + " --outcome <name>"
}

// printShowHeader prints the status, category, and waiting_on of the shown task
// ahead of the generic dump, and points a workflow task at "workflow get".
func printShowHeader(raw json.RawMessage, prog string, stdout io.Writer) {
	var detail struct {
		Task map[string]any `json:"task"`
	}
	if json.Unmarshal(raw, &detail) != nil || detail.Task == nil {
		return
	}
	line := func(name string) {
		value, _ := detail.Task[name].(string)
		fmt.Fprintln(stdout, strings.TrimRight(name+": "+value, " "))
	}
	line("status")
	line("category")
	line("waiting_on")
	if digest, _ := detail.Task["workflow_digest"].(string); digest != "" {
		key, _ := detail.Task["key"].(string)
		fmt.Fprintf(stdout, "workflow: see %s workflow get %s\n", prog, key)
	}
}

// printWorkflow renders the WorkflowView of task key as text. It reports false
// when raw is not one, so the caller falls back to the generic dump.
func printWorkflow(raw json.RawMessage, prog, key string, stdout io.Writer) bool {
	var view workflowView
	if json.Unmarshal(raw, &view) != nil || view.Name == "" {
		return false
	}
	field := func(name, value string) { fmt.Fprintln(stdout, strings.TrimRight(name+": "+value, " ")) }
	field("workflow", view.Name+"@"+view.Version)
	field("status", view.Status)
	field("category", view.Category)
	field("waiting_on", view.WaitingOn)
	if view.PausedReason != "" {
		field("paused", view.PausedReason)
	}
	field("owner", view.Owner)
	field("holder", view.Holder)
	fmt.Fprintln(stdout, "outcomes:")
	for _, outcome := range view.Outcomes {
		line := fmt.Sprintf("  %s -> %s", outcome.On, outcome.To)
		if len(outcome.Requires) > 0 {
			line += "  requires: " + strings.Join(outcome.Requires, ", ")
		}
		if len(outcome.Missing) > 0 {
			line += "  missing: " + strings.Join(outcome.Missing, ", ")
		}
		if len(outcome.Checks) > 0 {
			line += "  checks: " + strings.Join(describedChecks(outcome), ", ")
		}
		fmt.Fprintln(stdout, line)
	}
	if len(view.Outcomes) > 0 && key != "" {
		field("next", advanceCommand(prog, key, view.Status))
	}
	fmt.Fprintln(stdout, "artifacts:")
	artifacts := append([]artifact(nil), view.Artifacts...)
	sort.SliceStable(artifacts, func(i, j int) bool { return artifacts[i].Name < artifacts[j].Name })
	for _, artifact := range artifacts {
		fmt.Fprintf(stdout, "  %s  %s  %s\n", artifact.Name, artifact.Author, preview(artifact.Value))
	}
	printReachedBy(view, stdout)
	if last := view.LastRequest; last != nil {
		line := fmt.Sprintf("#%d %s %s by %s", last.ID, last.Outcome, last.State, last.Actor)
		if last.ResultMessage != "" {
			line += ": " + last.ResultMessage
		}
		field("last_request", line)
	}
	return true
}

// printReachedBy prints the outcome and message that led to the current status,
// the message whole and fenced as data, as the Goal block cuts it.
func printReachedBy(view workflowView, stdout io.Writer) {
	if len(view.Visits) < 2 {
		return
	}
	prev, current := view.Visits[len(view.Visits)-2], view.Visits[len(view.Visits)-1]
	line := "Reached by: "
	if prev.Outcome != "" {
		line += fmt.Sprintf("outcome %s of %s", terminalSafe(prev.Outcome), terminalSafe(prev.Status))
	} else {
		line += "a move out of " + terminalSafe(prev.Status)
	}
	if current.EnteredBy != "" {
		line += ", entered by " + terminalSafe(current.EnteredBy)
	}
	fmt.Fprintln(stdout, line)
	if prev.Message == "" {
		return
	}
	text := terminalText(prev.Message)
	fence := taskwire.FenceFor(text, 3)
	fmt.Fprintf(stdout, "message:\n%s\n%s\n%s\n", fence, strings.TrimRight(text, "\n"), fence)
}

// terminalSafe folds a value onto one line without control characters.
func terminalSafe(value string) string {
	return strings.Join(strings.Fields(terminalText(value)), " ")
}

// terminalText drops control characters other than newline and tab, which
// would act on the operator's terminal.
func terminalText(value string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.Is(unicode.Cc, r) {
			return -1
		}
		return r
	}, value)
}

// preview folds a value onto one line and caps it at previewRunes runes.
func preview(value string) string {
	// Control characters, ESC included, would act on the operator's terminal.
	cleaned := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) {
			return ' '
		}
		return r
	}, value)
	folded := strings.Join(strings.Fields(cleaned), " ")
	runes := []rune(folded)
	if len(runes) <= previewRunes {
		return folded
	}
	return string(runes[:previewRunes-1]) + "…"
}
