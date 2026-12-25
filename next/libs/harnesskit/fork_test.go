package harnesskit

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestForkUnsupported(t *testing.T) {
	for _, tc := range []struct{ name, mode string }{
		{"codex", "exec"}, {"codex", "tmux"}, {"claude", "session"}, {"opencode", "session"},
	} {
		c := Config{Harness: tc.name, Mode: tc.mode, CWD: t.TempDir(), ForkSessionID: "original", Bare: true}
		if caps, err := c.Catalog(); err != nil || caps.Fork != Unsupported {
			t.Errorf("%v: %v, %v", tc, caps.Fork, err)
		}
		if _, err := New(c); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%v: %v", tc, err)
		}
	}
	c := Config{Harness: "codex", CWD: t.TempDir(), Env: []string{"PATH="}, ForkSessionID: "original", SessionID: "other"}
	if _, err := New(c); !errors.Is(err, ErrInvalid) {
		t.Errorf("resume and fork: %v", err)
	}
}

func TestCodexFork(t *testing.T) {
	for _, tc := range []struct {
		result string
		want   error
	}{
		{"new", nil},
		{"original", ErrRejected},
		{"  ", ErrRejected},
		{"", ErrRejected},
		{"refused", ErrUnsupported},
	} {
		t.Run(tc.result, func(t *testing.T) {
			c := fake(t, "codex")
			c.ForkSessionID = "original"
			c.Env = append(c.Env, "UNKNOWN_VERSION=1", "FORK_RESULT="+tc.result)
			s, err := Open(t.Context(), c)
			if err == nil {
				defer s.Close()
				if s.ID() != "new" || s.Capabilities().Fork != Supported || s.Capabilities().Resume != Supported {
					t.Errorf("forked session %q, support %v, resume %v", s.ID(), s.Capabilities().Fork, s.Capabilities().Resume)
				}
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
			calls, err := os.ReadFile(filepath.Join(c.CWD, "calls"))
			if err != nil || string(calls) != "thread/fork original\n" {
				t.Fatalf("unexpected requests %q, %v", calls, err)
			}
		})
	}
}

func TestCodexForkWithoutVersion(t *testing.T) {
	c := processFixture(t, "codex", "session", "exit 1")
	c.ForkSessionID = "original"
	caps, err := c.PermissionCatalog(t.Context())
	if err != nil || caps.Fork != Supported {
		t.Fatal(caps, err)
	}
	if _, err := ResolvePermission(Thread, "ask", caps); err != nil {
		t.Fatal(err)
	}
	if _, err = Preflight(t.Context(), c); err != nil {
		t.Fatal(err)
	}
}

func TestForkProxyRequiresConfig(t *testing.T) {
	c := processFixture(t, "codex", "session", "echo private-version")
	c.ForkSessionID = "original"
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	caps, err := Preflight(t.Context(), c)
	if !errors.Is(err, ErrUnsupported) || caps.Proxy != Unsupported || caps.Version != "" {
		t.Errorf("unsupported CLI reached fork route: %v, %v", caps.Proxy, err)
	}
}

func TestCodexForkPermissions(t *testing.T) {
	c := fake(t, "codex")
	c.Env = append(c.Env, "UNKNOWN_VERSION=1")
	c.ForkSessionID = "original"
	c.PermissionMode = "ask"
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	c.Env = append(c.Env, "TEST_SETTINGS=1")
	c.PermissionMode = "auto-review"
	s, err = Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}
