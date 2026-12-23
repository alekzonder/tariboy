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
