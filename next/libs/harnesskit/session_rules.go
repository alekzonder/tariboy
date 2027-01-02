package harnesskit

// ResumeAcrossCWD reports whether changing directories preserves a session binding.
func ResumeAcrossCWD(harness string) bool {
	return harness == "codex"
}

// CanReadHistory allows a read-only Codex probe after an inconclusive handshake.
func CanReadHistory(harness string, history Support) bool {
	return history == Supported || harness == "codex" && history == Unknown
}

// SafeSessionError filters diagnostics from a session result before persistence.
func SafeSessionError(harness, code, message string) (string, string) {
	if harness != "codex" || code != codexModelNotFound {
		return "", ""
	}
	if CodexErrorModel(message) == "" {
		return code, ""
	}
	return code, message
}

// HistoryAction tells clients whether to read now, wait for idle or skip replay.
func (c Config) HistoryAction(history Support, running, busy bool) string {
	if Rules(c.Harness).ExclusiveHistory && (busy || c.Iteration && running) {
		return "wait"
	}
	if c.CanReadHistory(history, running) {
		return "read"
	}
	return "unavailable"
}

// CanReadHistory includes probes for finished iterations with static capabilities.
func (c Config) CanReadHistory(history Support, running bool) bool {
	completed := c.Iteration && !running && DescribeMode(c.Mode).Session
	return c.SessionID != "" && (CanReadHistory(c.Harness, history) || completed && history == Unknown)
}

// SessionRules are available without starting or locating an executable.
type SessionRules struct {
	ExclusiveHistory, LinkInputs, Fork, MaySteer, StructuredExec bool
}

func Rules(name string) SessionRules {
	return SessionRules{
		ExclusiveHistory: name == "opencode",
		LinkInputs:       name == "opencode",
		Fork:             name == "codex",
		MaySteer:         name != "claude",
		StructuredExec:   name == "codex",
	}
}

func CanSendIteration(name, mode string) bool {
	return mode == "tmux" || mode == "session" && Rules(name).MaySteer
}

// CanFork checks the session state before the native fork operation validates the source.
func (c Config) CanFork(status string, running bool) bool {
	return Rules(c.Harness).Fork && DescribeMode(c.Mode).Session && c.SessionID != "" && status != "lost" && (!running || !c.Iteration && status == "ready")
}
