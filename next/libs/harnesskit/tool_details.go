package harnesskit

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// Shell assignments also match ordinary source code in multiline commands.
const redactToolCalls = false

var (
	assignment    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*=[a-zA-Z0-9_./-]*$`)
	identifier    = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,95}$`)
	fileName      = regexp.MustCompile(`^[a-zA-Z0-9_./-]{1,180}$`)
	shell         = regexp.MustCompile(`^(?:/[^ ]*/)?(?:ba|z|da)?sh +-(?:lc|c) +(.+)$`)
	program       = regexp.MustCompile(`^(?:pwd|ls|cat|head|tail|find|rg|grep|sed|awk|wc|sort|uniq|cut|echo|printf|cd|mkdir|touch|cp|mv|rm|chmod|which|env|date|whoami|id|uname|ps|df|du|stat|git|gh|go|gofmt|make|cargo|rustc|node|npm|npx|pnpm|yarn|bun|python3?|uv|pip|bash|sh|zsh|curl|wget|jq|docker|tmux|tariboy(?:-mail)?|tmail|apply_patch|test|true|false)$`)
	commandOption = regexp.MustCompile(`^(?:--(?:short|branch|stat|files|version|help|porcelain|json|cached|oneline|all|check)|-(?:a|l|la|al|s|sb|u|n|v|p|h|r|i|q|f|R|C|F|S|race)|\.|\.\/\.\.\.)$`)
	action        = regexp.MustCompile(`^(?:status|log|diff|add|checkout|switch|branch|commit|push|pull|fetch|rebase|merge|show|rev-parse|clone|ls-files|pr|issue|list|view|checks|create|run|build|test|check|fmt|vet|lint|install|generate|version|help|mod|mail|inbox|read|send|reply|thread|agent|get|search|history|start|stop|update)$`)
)

func toolName(name string) string {
	if identifier.MatchString(name) {
		return name
	}
	return ""
}

func toolCall(name string, input object) string {
	if name == "" || input == nil {
		return ""
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(maskArgument("", input)); err != nil {
		return ""
	}
	return name + "(" + strings.TrimSuffix(b.String(), "\n") + ")"
}

var credentialKey = regexp.MustCompile(`(?i)(?:^auth|authorization|cookie|password|passwd|passphrase|secret|token|api[-_]?key|access[-_]?key|private[-_]?key|credentials?|^env)$`)

func maskArgument(key string, value any) any {
	if !redactToolCalls {
		return value
	}
	if credentialKey.MatchString(key) {
		return "[redacted]"
	}
	switch v := value.(type) {
	case object:
		out := make(object, len(v))
		for k, item := range v {
			out[k] = maskArgument(k, item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = maskArgument(key, item)
		}
		return out
	case string:
		return maskCredentials(v, key == "command")
	}
	return value
}

func toolPaths(entries []object) string {
	var paths []string
	for _, entry := range entries {
		if path := str(entry, "path"); fileName.MatchString(path) && !sensitiveOutput.MatchString(path) {
			if len(paths) == 3 {
				paths = append(paths, "…")
				break
			}
			paths = append(paths, path)
		}
	}
	return strings.Join(paths, ", ")
}

func (e *Event) setToolInput(input object) {
	if command := str(input, "command"); command != "" {
		e.setCommand(command)
		return
	}
	for _, k := range []string{"file_path", "filePath", "path", "notebook_path"} {
		if path := str(input, k); fileName.MatchString(path) && !sensitiveOutput.MatchString(path) {
			e.Detail = path
			return
		}
	}
}

// Keep the original compact Detail field for older clients.
func commandSummary(command string) string {
	command = strings.TrimSpace(command)
	first, rest, _ := strings.Cut(command, "\n")
	if match := shell.FindStringSubmatch(first); match != nil {
		first = strings.Trim(match[1], "'\"")
	}
	words := strings.Fields(strings.ReplaceAll(first, ";", " ; "))
	var out []string
	bin := ""
	for _, word := range words {
		if len(out) >= 12 {
			rest = "…"
			break
		}
		if bin == "" {
			if assignment.MatchString(word) {
				continue
			}
			bin = filepath.Base(word)
			if !fileName.MatchString(word) || !program.MatchString(bin) {
				rest = "…"
				break
			}
			word = bin
		} else if word == "&&" || word == "||" || word == "|" || word == ";" {
			bin = ""
		} else if !commandOption.MatchString(word) && !action.MatchString(word) && !commandPath(bin, word) {
			rest = "…"
			break
		}
		out = append(out, word)
	}
	if len(out) == 0 {
		return ""
	}
	if rest != "" {
		out = append(out, "…")
	}
	return "$ " + strings.Join(out, " ")
}

func commandPath(bin, word string) bool {
	switch bin {
	case "ls", "cat", "cd", "head", "tail", "stat", "go", "gofmt":
		return fileName.MatchString(word) && (strings.HasPrefix(word, "./") || strings.HasPrefix(word, "/") || strings.HasSuffix(word, ".md") || strings.HasSuffix(word, ".go"))
	}
	return false
}

// Mask common credential forms before the command crosses the event boundary.
// Shell source can contain arbitrary private text, so treat events as private.
const shellValue = `(?:"(?:\\.|[^"\\])*"|'[^']*'|\\.|[^\s;|&'"\\])+`

var (
	commandEnv    = regexp.MustCompile(`(^|[\s;|&'"])([A-Za-z_][A-Za-z0-9_]*=)` + shellValue)
	commandFlag   = regexp.MustCompile(`(?i)(--(?:[\w-]+-)?(?:token|secret|password|passwd|api[-_]?key|access[-_]?key|body|cookie|user)(?:=|\s+))` + shellValue)
	commandHeader = regexp.MustCompile(`(?i)((?:authorization|x-api-key|cookie):\s*(?:(?:bearer|basic|token)\s+)?)[^\s'";]+`)
	commandUser   = regexp.MustCompile(`(-u\s*)['"]?[^\s:'"]+:[^\s;'"]+`)
	commandURL    = regexp.MustCompile(`(?i)(https?://)[^/@\s'"]+@`)
	commandQuery  = regexp.MustCompile(`(?i)([?&](?:access_token|token|key|api_key|password|secret)=)[^&\s;'"#]+`)
)

func (e *Event) setCommand(command string) {
	if command == "" {
		return
	}
	e.Detail = commandSummary(command)
	e.Command = maskCredentials(command, true)
}

func maskCredentials(command string, shell bool) string {
	if !redactToolCalls {
		return command
	}
	if shell {
		command = commandEnv.ReplaceAllString(command, "${1}${2}[redacted]")
	}
	command = commandFlag.ReplaceAllString(command, "${1}[redacted]")
	command = commandHeader.ReplaceAllString(command, "${1}[redacted]")
	command = commandUser.ReplaceAllString(command, "${1}[redacted]")
	command = commandURL.ReplaceAllString(command, "${1}[redacted]@")
	return commandQuery.ReplaceAllString(command, "${1}[redacted]")
}

// Suppress the whole preview for possible credential dumps, including multiline values.
var sensitiveOutput = regexp.MustCompile(`(?im)(-----BEGIN .*PRIVATE KEY|\bbearer\s+|\b(?:sk-|gh[pousr]_)[a-z0-9_-]{12,}|(?:auth|authorization|cookie|password|passwd|passphrase|secret|token|api[-_]?key|access[-_]?key|private[-_]?key|credentials?)["']?\s*[:=]|^\s*(?:export\s+)?[\w]+\s*=)`)

// SensitiveText reports likely credentials that must stay out of public metadata.
func SensitiveText(text string) bool {
	return sensitiveOutput.MatchString(text) || commandURL.MatchString(text) || commandQuery.MatchString(text)
}

func commandOutput(output string) string {
	if output == "" {
		return ""
	}
	output = strings.Map(func(r rune) rune {
		if r != '\n' && !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, strings.TrimRight(output, "\r\n"))
	if redactToolCalls && sensitiveOutput.MatchString(output) {
		return "[redacted]"
	}
	output = maskCredentials(output, true)
	// Bound both the displayed lines and bytes carried by private event buffers.
	if strings.Count(output, "\n") >= 8 {
		head, tail := output, output
		for range 4 {
			head = head[strings.IndexByte(head, '\n')+1:]
			tail = tail[:strings.LastIndexByte(tail, '\n')]
		}
		output = output[:len(output)-len(head)] + "…" + output[len(tail):]
	}
	if len(output) > 2048 {
		output = strings.ToValidUTF8(output[:1020], "") + "\n…\n" + strings.ToValidUTF8(output[len(output)-1020:], "")
	}
	return output
}

// Permissions appear in thread lists. Keep only the allowlisted summary or path.
func permissionDetail(input object) string {
	if command := str(input, "command"); command != "" {
		detail := commandSummary(command)
		if sensitiveOutput.MatchString(detail) {
			return ""
		}
		return detail
	}
	var e Event
	e.setToolInput(input)
	return e.Detail
}
