package harnesskit

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestNoImplicitFullAccess(t *testing.T) {
	for _, mode := range []string{"exec", "tmux"} {
		for _, name := range []string{"codex", "claude", "cursor"} {
			for _, permission := range []string{"", "default"} {
				c := Config{Mode: mode, Harness: name, Bare: true, PermissionMode: permission}
				args, _, err := c.launch(name)
				if err != nil {
					t.Fatal(err)
				}
				for _, flag := range []string{"--yolo", "--dangerously-skip-permissions", "--force", "--dangerously-bypass-approvals-and-sandbox", "--permission-mode", "--approve-for-me"} {
					if slices.Contains(args, flag) {
						t.Errorf("%s %s %q: %s", name, mode, permission, flag)
					}
				}
			}
		}
	}
}

func TestPermissionPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, mode string
		iteration  bool
		want       string
	}{
		{"codex", "session", false, "ask"},
		{"codex", "session", true, "auto-review"},
		{"codex", "exec", true, "auto-review"},
		{"codex", "tmux", true, "auto-review"},
		{"claude", "session", true, "deny"},
		{"claude", "exec", true, "deny"},
		{"opencode", "session", false, ""},
		{"stub", "exec", true, ""},
	} {
		c := Config{Harness: tc.name, Mode: tc.mode, Iteration: tc.iteration, CWD: t.TempDir()}
		caps, err := c.Catalog()
		if err != nil {
			t.Fatal(err)
		}
		field := caps.Fields["permission_mode"]
		wantAsk := (tc.name == "codex" || tc.name == "claude") && tc.mode != "exec"
		if field.Default != tc.want || !slices.Contains(field.Values, "default") || slices.Contains(field.Values, "ask") != wantAsk {
			t.Errorf("%s %s iteration=%v: %+v", tc.name, tc.mode, tc.iteration, field)
		}
		c.PermissionMode = "default"
		if err = c.Validate(t.Context()); err != nil {
			t.Error(tc.name, err)
		}
		c.PermissionMode = "yolo"
		err = c.Validate(t.Context())
		if !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s accepted native permission: %v", tc.name, err)
			continue
		}
		for _, part := range []string{"yolo", tc.name, tc.mode, "default"} {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("missing %s in %s", part, err)
			}
		}
	}
}

func TestPermissionLaunch(t *testing.T) {
	for _, tc := range []struct{ harness, mode, permission, flag string }{
		{"codex", "exec", "auto-review", "--approve-for-me"},
		{"codex", "tmux", "deny", `approval_policy="never"`},
		{"codex", "exec", "read-only", "read-only"},
		{"codex", "tmux", "ask", `approvals_reviewer="user"`},
		{"codex", "exec", "full-access", "--yolo"},
		{"claude", "tmux", "accept-edits", "acceptEdits"},
		{"claude", "exec", "deny", "dontAsk"},
		{"claude", "exec", "full-access", "bypassPermissions"},
	} {
		c := Config{Harness: tc.harness, Mode: tc.mode, PermissionMode: tc.permission, Bare: true, CWD: t.TempDir()}
		if err := c.Validate(t.Context()); err != nil {
			t.Fatal(tc, err)
		}
		args, _, err := c.launch(tc.harness)
		if err != nil || !slices.Contains(args, tc.flag) {
			t.Errorf("%v: %v %v", tc, args, err)
		}
	}
}

func TestPermissionVersion(t *testing.T) {
	c := fake(t, "codex")
	c.Env = append(c.Env, "UNKNOWN_VERSION=1")
	caps, _ := Discover(t.Context(), c)
	if !slices.Equal(caps.Fields["permission_mode"].Values, []string{"default"}) {
		t.Fatal(caps)
	}
	c.PermissionMode = "ask"
	if _, err := Open(t.Context(), c); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	c = processFixture(t, "claude", "exec", `if [ "$1" = --version ]; then echo 2.1.346-beta; fi`)
	c.PermissionMode = "accept-edits"
	if caps, err := Preflight(t.Context(), c); !errors.Is(err, ErrUnsupported) || !slices.Equal(caps.Fields["permission_mode"].Values, []string{"default"}) {
		t.Fatal(caps, err)
	}
}

func TestPermissionConfirmation(t *testing.T) {
	c := Config{Harness: "codex", PermissionMode: "ask"}
	p := object{"approvalPolicy": "on-request", "sandbox": "workspace-write", "approvalsReviewer": "user"}
	r := object{"thread": object{"id": "id"}, "approvalPolicy": "on-request", "sandbox": object{"type": "workspaceWrite"}, "approvalsReviewer": "auto_review"}
	s := Session{}
	if err := s.confirmCodex(c, p, r); !errors.Is(err, ErrUnsupported) {
		t.Fatal("wrong reviewer accepted", err)
	}
	r["approvalsReviewer"] = "user"
	r["sandbox"] = object{"type": "dangerFullAccess"}
	if err := s.confirmCodex(c, p, r); !errors.Is(err, ErrUnsupported) {
		t.Fatal("unrestricted sandbox accepted", err)
	}
}

func TestPermissionSubject(t *testing.T) {
	caps, err := Catalog("codex", "session")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResolvePermission("unknown", "", caps); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if got, err := ResolvePermission(Agent, "ask", caps); err != nil || got != "ask" {
		t.Fatal(err)
	}
	if got, err := ResolvePermission(Thread, "", caps); err != nil || got != "ask" {
		t.Fatal(got, err)
	}
}

func TestClaudePermissionSession(t *testing.T) {
	for _, mode := range []string{"ask", "accept-edits", "deny", "full-access", "default"} {
		c := fake(t, "claude")
		c.PermissionMode = mode
		s, err := Open(t.Context(), c)
		if err != nil {
			t.Fatal(mode, err)
		}
		if got := s.Capabilities().PermissionMode; got != mode {
			t.Errorf("%s became %s", mode, got)
		}
		s.Close()
	}
}

func TestPermissionProbesStripCredentials(t *testing.T) {
	for _, source := range []string{"configured", "inherited"} {
		t.Run(source, func(t *testing.T) {
			c := processFixture(t, "codex", "exec", `
test "$1" = --version || exit 1
test -z "$OPENAI_API_KEY$ANTHROPIC_AUTH_TOKEN$CLAUDE_CODE_OAUTH_TOKEN" || exit 2
test -z "$CLAUDE_CODE_USE_BEDROCK$OPENCODE_CONFIG_CONTENT$TARIBOY_PROXY_URL" || exit 3
echo codex-cli 0.178.0`)
			for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "OPENCODE_CONFIG_CONTENT", "TARIBOY_PROXY_URL"} {
				if source == "inherited" {
					t.Setenv(key, "private")
				} else {
					c.Env = append(c.Env, key+"=private")
				}
			}
			if source == "inherited" {
				t.Setenv("PATH", c.CWD)
				c.Env = nil
			}
			caps, err := c.PermissionCatalog(t.Context())
			if err != nil || caps.Fields["permission_mode"].Default != "auto-review" {
				t.Errorf("permission catalog could not verify the clean probe: %v, %v", caps.Version, err)
			}
			c.PermissionMode = "auto-review"
			if _, err := Preflight(t.Context(), c); err != nil {
				t.Errorf("permission preflight failed: %v", err)
			}
		})
	}
}
