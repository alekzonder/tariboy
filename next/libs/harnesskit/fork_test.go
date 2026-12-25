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
	c := Config{Harness: "codex", CWD: t.TempDir(), ForkSessionID: "original", SessionID: "other"}
	if _, err := New(c); !errors.Is(err, ErrInvalid) {
		t.Errorf("resume and fork: %v", err)
	}
}

func TestCodexFork(t *testing.T) {
	for _, tc := range []struct {
		version, result string
		want            error
	}{
		{"0.178.0", "new", nil},
		{"0.179.0", "new", nil},
		{"0.180.0", "new", nil},
		{"0.178.0", "original", ErrRejected},
		{"0.178.0", "  ", ErrRejected},
		{"0.178.0", "", ErrRejected},
		{"0.178.0", "refused", ErrRejected},
		{"0.1.0", "new", ErrUnsupported},
	} {
		t.Run(tc.version+"/"+tc.result, func(t *testing.T) {
			c := fake(t, "codex")
			c.ForkSessionID = "original"
			c.Env = append(c.Env, "CODEX_VERSION="+tc.version, "FORK_RESULT="+tc.result)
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
			if tc.want == ErrUnsupported {
				if !os.IsNotExist(err) {
					t.Fatalf("unverified version got %s", calls)
				}
			} else if err != nil || string(calls) != "thread/fork original\n" {
				t.Fatalf("unexpected requests %q, %v", calls, err)
			}
		})
	}
}

func TestCodexForkProbe(t *testing.T) {
	for version, want := range map[string]Support{"0.178.0": Supported, "0.179.0": Supported, "0.180.0": Supported, "0.1.0": Unsupported} {
		c := processFixture(t, "codex", "session", "echo codex-cli "+version)
		c.ForkSessionID = "original"
		caps, err := c.PermissionCatalog(t.Context())
		if err != nil || caps.Fork != want {
			t.Errorf("catalog %s: %v, %v", version, caps.Fork, err)
		}
		if version == "0.180.0" {
			if _, err := ResolvePermission(Thread, "ask", caps); !errors.Is(err, ErrUnsupported) {
				t.Error("0.180.0 permits unverified ask")
			}
		}
		caps, err = Preflight(t.Context(), c)
		if want == Unsupported {
			if !errors.Is(err, ErrUnsupported) {
				t.Errorf("unverified fork: %v", err)
			}
		} else if err != nil || caps.Fork != Supported {
			t.Errorf("preflight %s: %v, %v", version, caps.Fork, err)
		}
	}
}

func TestForkProxyVersionRedacted(t *testing.T) {
	c := processFixture(t, "codex", "session", "echo private-version")
	c.ForkSessionID = "original"
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	caps, err := Preflight(t.Context(), c)
	if !errors.Is(err, ErrUnsupported) || caps.Proxy != Unsupported || caps.Version != "" {
		t.Errorf("unknown version reached fork route: %v, %v", caps.Proxy, err)
	}
}

func TestCodex180ForkKeepsNativeDefaults(t *testing.T) {
	c := fake(t, "codex")
	c.Env = append(c.Env, "CODEX_VERSION=0.180.0")
	c.ForkSessionID = "original"
	c.PermissionMode = "ask"
	if _, err := Open(t.Context(), c); !errors.Is(err, ErrUnsupported) {
		t.Errorf("ask: %v", err)
	}
	c.PermissionMode = "default"
	c.Proxy = &Proxy{BaseURL: "http://127.0.0.1:4567/lease/v1"}
	if _, err := Open(t.Context(), c); !errors.Is(err, ErrUnsupported) {
		t.Errorf("proxy: %v", err)
	}
}
