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
