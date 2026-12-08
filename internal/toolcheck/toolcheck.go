// Package toolcheck reports host commands the daemon and its agents need but
// cannot find on the daemon PATH, which is the PATH iterations start from.
package toolcheck

import (
	"os/exec"
	"strings"
	"sync/atomic"
)

// Tool names one missing command, what needs it and how to get it.
type Tool struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Install string `json:"install"`
}

// Result is "ready" when every tool resolves and "error" otherwise.
type Result struct {
	State        string `json:"state"`
	MissingTools []Tool `json:"missing_tools"`
	Message      string `json:"message,omitempty"`
}

var required = []Tool{
	{"tmux", "agent terminal sessions", "install tmux with the system package manager"},
	{"bash", "running iterations", "install bash with the system package manager"},
	{"python3", "agent tool scripts", "install Python 3 with the system package manager"},
	{"git", "adding and refreshing Stores", "install git with the system package manager"},
	{"npx", "building images that carry skills-lock.json", "install Node.js (npm ships npx)"},
	{"tariboy", "the tariboy command inside agents", "install the Tariboy CLI and put ~/.local/bin on PATH"},
	{"ttasks", "the ttasks command inside agents", "install the Tariboy CLI and put ~/.local/bin on PATH"},
	{"tmail", "the tmail command inside agents", "install the Tariboy CLI and put ~/.local/bin on PATH"},
	{"tscripts", "the tscripts command inside agents", "install the Tariboy CLI and put ~/.local/bin on PATH"},
}

// modulePrograms names the required tools that a module ships as an agent
// program rather than the core. Each is required only while a serving module
// links it (see SetActivePrograms). It is empty while the core still ships
// every agent command itself.
var modulePrograms = map[string]bool{}

// activePrograms reports whether a serving module links an agent program.
var activePrograms atomic.Pointer[func(name string) bool]

// SetActivePrograms installs the check that reports whether a serving module
// links the named agent program; nil removes it, and then no module program
// is active. The daemon installs it once at start.
func SetActivePrograms(active func(name string) bool) {
	if active == nil {
		activePrograms.Store(nil)
		return
	}
	activePrograms.Store(&active)
}

// requiredNow reports whether tool is required: a core tool always, a module
// program only while a serving module links it.
func requiredNow(tool Tool) bool {
	if !modulePrograms[tool.Name] {
		return true
	}
	active := activePrograms.Load()
	return active != nil && (*active)(tool.Name)
}

var harnesses = []string{"claude", "codex", "opencode", "agent"}

// Harness reports whether one harness CLI is on the daemon PATH.
type Harness struct {
	Type    string `json:"type"`
	Found   bool   `json:"found"`
	Install string `json:"install"`
}

// harnessTools maps each harness type except stub to its executable.
var harnessTools = []struct{ typ, exe, install string }{
	{"claude", "claude", "install Claude Code and put claude on the daemon PATH"},
	{"codex", "codex", "install Codex CLI and put codex on the daemon PATH"},
	{"opencode", "opencode", "install OpenCode and put opencode on the daemon PATH"},
	{"cursor", "agent", "install Cursor Agent and put agent on the daemon PATH"},
}

// Harnesses resolves every harness CLI with the same lookup as Check.
func Harnesses() []Harness {
	out := make([]Harness, len(harnessTools))
	for i, h := range harnessTools {
		_, err := exec.LookPath(h.exe)
		out[i] = Harness{Type: h.typ, Found: err == nil, Install: h.install}
	}
	return out
}

// Missing returns the required tool named name when it is not on PATH.
func Missing(name string) (Tool, bool) {
	for _, tool := range required {
		if tool.Name == name && requiredNow(tool) {
			_, err := exec.LookPath(name)
			return tool, err != nil
		}
	}
	return Tool{}, false
}

// Check resolves every tool on the current PATH.
func Check() Result {
	var missing []Tool
	for _, tool := range required {
		if !requiredNow(tool) {
			continue
		}
		if _, err := exec.LookPath(tool.Name); err != nil {
			missing = append(missing, tool)
		}
	}
	if !anyFound(harnesses) {
		missing = append(missing, Tool{
			Name:    strings.Join(harnesses, " | "),
			Purpose: "at least one agent harness",
			Install: "install Claude Code, Codex, OpenCode or Cursor Agent",
		})
	}
	if len(missing) == 0 {
		return Result{State: "ready", MissingTools: []Tool{}}
	}
	names := make([]string, len(missing))
	for i, tool := range missing {
		names[i] = tool.Name
	}
	return Result{
		State:        "error",
		MissingTools: missing,
		Message:      "missing required tools: " + strings.Join(names, ", ") + "; install them on the daemon host",
	}
}

func anyFound(names []string) bool {
	for _, name := range names {
		if _, err := exec.LookPath(name); err == nil {
			return true
		}
	}
	return false
}
