package harnesskit

import (
	"path/filepath"
	"regexp"
	"strings"
)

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

func toolPaths(entries []object) string {
	var paths []string
	for _, entry := range entries {
		if path := str(entry, "path"); fileName.MatchString(path) {
			if len(paths) == 3 {
				paths = append(paths, "…")
				break
			}
			paths = append(paths, path)
		}
	}
	return strings.Join(paths, ", ")
}

func toolInput(input object) string {
	if command := str(input, "command"); command != "" {
		return commandSummary(command)
	}
	for _, k := range []string{"file_path", "filePath", "path", "notebook_path"} {
		if path := str(input, k); fileName.MatchString(path) {
			return path
		}
	}
	return ""
}

// Construct a preview from known words only. Never copy a shell tail, title,
// environment, free-form argument or output into a persistent event.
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
