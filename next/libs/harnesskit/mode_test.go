package harnesskit

import "testing"

func TestModeFeatures(t *testing.T) {
	for mode, want := range map[string]ModeFeatures{
		"":        {Session: true, Send: true},
		"session": {Session: true, Send: true},
		"tmux":    {Terminal: true, Send: true},
		"exec":    {},
	} {
		got := DescribeMode(mode)
		caps, err := Catalog("codex", mode)
		if err != nil || got != want || caps.Send != support(got.Send) || caps.Terminal != support(got.Terminal) {
			t.Errorf("mode %q: %+v, catalog send=%s terminal=%s, %v", mode, got, caps.Send, caps.Terminal, err)
		}
	}
	if _, err := New(Config{Harness: "codex", Mode: "invalid"}); err != ErrUnsupported {
		t.Fatalf("unknown mode: %v", err)
	}
}
