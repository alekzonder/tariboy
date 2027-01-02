package harnesskit

import "testing"

func TestSessionRules(t *testing.T) {
	for _, name := range []string{"codex", "claude", "opencode", "cursor", "stub", "other", ""} {
		if ResumeAcrossCWD(name) != (name == "codex") {
			t.Errorf("%q: unexpected resume policy", name)
		}
		for _, support := range []Support{Supported, Unknown, Unsupported, ""} {
			want := support == Supported || name == "codex" && support == Unknown
			if CanReadHistory(name, support) != want {
				t.Errorf("%q: unexpected history policy for %q", name, support)
			}
		}
	}
}

func TestSafeSessionError(t *testing.T) {
	const code = "model_not_found"
	const message = "The 'gpt-5.4' model is not supported when using Codex with a ChatGPT account."
	for _, tc := range []struct{ harness, code, message, wantCode, wantMessage string }{
		{"codex", code, message, code, message},
		{"codex", code, message + " secret", code, ""},
		{"codex", "private", message, "", ""},
		{"claude", code, message, "", ""},
		{"", code, message, "", ""},
	} {
		gotCode, gotMessage := SafeSessionError(tc.harness, tc.code, tc.message)
		if gotCode != tc.wantCode || gotMessage != tc.wantMessage {
			t.Errorf("%q, %q: got %q, %q", tc.harness, tc.code, gotCode, gotMessage)
		}
	}
}

func TestHistoryAction(t *testing.T) {
	for _, name := range []string{"opencode", "claude", "codex"} {
		c := Config{Harness: name, Iteration: true, SessionID: "bound", Mode: "session"}
		if c.HistoryAction(Unknown, false, false) != "read" || c.HistoryAction(Unsupported, false, false) != "unavailable" {
			t.Fatalf("%s: completed iteration", name)
		}
		c.Mode = "exec"
		if name != "codex" && c.HistoryAction(Unknown, false, false) != "unavailable" {
			t.Fatalf("%s: exec history", name)
		}
	}
	c := Config{Harness: "opencode", SessionID: "bound"}
	if c.HistoryAction(Supported, true, true) != "wait" || c.HistoryAction(Supported, true, false) != "read" || c.HistoryAction(Unknown, false, false) != "unavailable" {
		t.Fatal("standalone exclusive history")
	}
	c.Iteration = true
	if c.HistoryAction(Supported, true, false) != "wait" {
		t.Fatal("exclusive iteration")
	}
}
