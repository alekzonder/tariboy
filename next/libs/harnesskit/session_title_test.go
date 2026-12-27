package harnesskit

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSessionTitle(t *testing.T) {
	for _, codex := range []bool{false, true} {
		s := Session{id: "native", codex: codex}
		notify := func(id string, title any) {
			f := frame{Method: "session/update", Params: object{"sessionId": id, "update": object{"sessionUpdate": "session_info_update", "title": title}}}
			if codex {
				f = frame{Method: "thread/name/updated", Params: object{"threadId": id, "threadName": title}}
			}
			s.dispatch(f)
		}
		notify("wrong", "other")
		if s.SessionTitle() != nil {
			t.Fatal("crossed session")
		}
		notify("native", "  Пример\n темы\x1b ")
		s.acpUpdate(object{"sessionUpdate": "session_info_update", "updatedAt": "2026"})
		if title := s.SessionTitle(); title == nil || *title != "Пример темы" || s.seq != 0 {
			t.Fatal(title, s.seq)
		}
		notify("native", strings.Repeat("ж", 1000))
		if title := s.SessionTitle(); title == nil || len([]rune(*title)) != 160 {
			t.Fatal(title)
		}
		notify("native", nil)
		if title := s.SessionTitle(); title == nil || *title != "" {
			t.Fatal("explicit clear lost")
		}
	}
}

func TestCodexInitialTitle(t *testing.T) {
	s := Session{}
	if err := s.confirmCodex(Config{}, object{}, object{"thread": object{"id": "native", "name": "Initial", "preview": "private prompt"}}); err != nil {
		t.Fatal(err)
	}
	if title := s.SessionTitle(); title == nil || *title != "Initial" {
		t.Fatal(title)
	}
}

func TestOfflineSessionTitle(t *testing.T) {
	for _, name := range []string{"opencode", "codex"} {
		c := fake(t, name)
		c.SessionID = "native"
		c.Env = append(c.Env, "READ_ONLY=1", "TITLES=1")
		events, title, err := c.ReadHistoryWithTitle(t.Context())
		if err != nil || len(events) != 1 || events[0].Text != "history" || title == nil || *title != "Test project" {
			t.Fatal(name, events, title, err)
		}
	}
}

func TestLiveTitleFallback(t *testing.T) {
	for _, name := range []string{"opencode", "codex"} {
		t.Run(name, func(t *testing.T) {
			c := fake(t, name)
			c.Env = append(c.Env, "TITLES=delayed")
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err = s.Send("test"); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "delta")
			nextEvent(t, s, "permission")
			if err = s.Cancel(); err != nil {
				t.Fatal(err)
			}
			nextEvent(t, s, "done")
			waitTitle(t, s, "Test project")
		})
	}
}

func waitTitle(t *testing.T, s *Session, want string) {
	t.Helper()
	for until := time.Now().Add(2 * time.Second); time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if title := s.SessionTitle(); title != nil && *title == want {
			return
		}
	}
	t.Fatalf("missing title %q", want)
}

func TestCodexResumeTitle(t *testing.T) {
	for mode, want := range map[string]string{"read": "Test project", "rename": "Newer", "clear": ""} {
		t.Run(mode, func(t *testing.T) {
			c := fake(t, "codex")
			c.SessionID = "native"
			c.Env = append(c.Env, "TITLES="+mode)
			s, err := Open(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			waitTitle(t, s, want)
		})
	}
}

func TestCodexTitleTimeoutKeepsSession(t *testing.T) {
	c := fake(t, "codex")
	c.Env = append(c.Env, "TITLES=timeout")
	s, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	s.lookupTitle(ctx, nil)
	if err := s.Send("still available"); err != nil {
		t.Fatal(err)
	}
	nextEvent(t, s, "delta")
}

func TestIgnoreUnboundTitle(t *testing.T) {
	var s Session
	s.dispatch(frame{Method: "session/update", Params: object{"update": object{"sessionUpdate": "session_info_update", "title": "Other"}}})
	if s.SessionTitle() != nil {
		t.Fatal("accepted a title without a session id")
	}
}
