package harnesskit

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"
)

func TestHarnessContract(t *testing.T) {
	c := fake(t, "codex")
	c.Iteration = true
	var pid int
	c.Started = func(p int) error { pid = p; return nil }
	h, err := New(c)
	if err != nil || pid != 0 || h.Status().State != "new" || h.Capabilities().Resume != Unknown {
		t.Fatal(err, pid)
	}
	defer h.Close()
	if h.Send("before-start") != ErrClosed {
		t.Fatal("send before start")
	}
	events := h.Events()
	if err = h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pid < 2 || h.Start(t.Context()) != ErrBusy || h.Events() != events {
		t.Fatal(pid)
	}
	if e := <-events; e.Kind != "started" || e.Seq != 1 {
		t.Fatal(e)
	}
	before := h.Status()
	if before.SessionID != "native" || before.PID != pid || before.StartedAt.IsZero() || before.Accepted {
		t.Fatal(before)
	}
	if _, err = h.Screen(); err != ErrUnsupported {
		t.Fatal(err)
	}
	if _, err = h.Attach(1, 1); err != ErrUnsupported {
		t.Fatal(err)
	}
	if h.SendKeys([]KeyItem{{Text: "Enter"}}) != ErrUnsupported || h.Resize(5, 5) != ErrUnsupported || h.Status().Seq != before.Seq {
		t.Fatal(h.Status())
	}
	if err = h.Send("hello"); err != nil {
		t.Fatal(err)
	}
	if st := h.Status(); !st.Accepted || st.TurnID != "turn" || st.RequestID != "turn" {
		t.Fatal(st)
	}
	for e := range events {
		if e.Kind == "permission" {
			break
		}
	}
	if h.Cancel() != nil || h.Send("late") != ErrBusy {
		t.Fatal(h.Status())
	}
	for range 2 {
		if h.Close() != nil || h.Status().State != "closed" {
			t.Fatal(h.Status())
		}
	}
	var last Event
	for e := range events {
		last = e
	}
	if last.Kind != "exited" || !h.Status().Accepted {
		t.Fatal(last, h.Status())
	}
	c.Harness = "stub"
	if h, err = New(c); h != nil || err != ErrUnsupported {
		t.Fatal(err)
	}
	caps, err := Catalog("stub", "exec")
	if err != nil || caps.Proxy != Unsupported || slices.Contains(caps.Modes, "session") {
		t.Fatal(caps, err)
	}
}

func TestDiscover(t *testing.T) {
	c := fake(t, "codex")
	c.Env = append(c.Env, "READ_ONLY=1")
	c.Model, c.Effort = "test", "new-effort"
	caps, err := Discover(t.Context(), c)
	if err != nil || !slices.Equal(caps.Fields["model"].Values, []string{"other", "test"}) || !slices.Equal(caps.Fields["effort"].Values, []string{"low"}) {
		t.Fatal(caps, err)
	}
	c.Model = "custom"
	caps, err = Discover(t.Context(), c)
	if err != nil || len(caps.Fields["effort"].Values) != 0 || caps.Model != c.Model {
		t.Fatal(caps, err)
	}
	c.Env = append(c.Env, "FAIL_PAGE=1")
	caps, err = Discover(t.Context(), c)
	if err != ErrRejected || !slices.Equal(caps.Fields["model"].Values, []string{"other"}) {
		t.Fatal(caps, err)
	}
	c.PermissionMode = "invented"
	if _, err = New(c); !errors.Is(err, ErrUnsupported) {
		t.Fatal(err)
	}
	c = fake(t, "claude")
	c.Env = append(c.Env, "READ_ONLY=1")
	c.Model = "alias"
	caps, err = Discover(t.Context(), c)
	if err != nil || !slices.Equal(caps.Fields["effort"].Values, []string{"high"}) {
		t.Fatal(caps, err)
	}
	c = fake(t, "opencode")
	c.Model = "other/alias"
	caps, err = Discover(t.Context(), c)
	if err != nil || !slices.Equal(caps.Fields["model"].Values, []string{"other/one"}) || caps.Fields["effort"].Support != Unknown {
		t.Fatal(caps, err)
	}
	c.Env = []string{}
	if caps, err = Discover(t.Context(), c); err == nil || caps.Installed || caps.Provider != "openai" {
		t.Fatal(caps, err)
	}
}

func TestHarnessContractSettings(t *testing.T) {
	for _, name := range []string{"codex", "opencode"} {
		c := fake(t, name)
		c.Model, c.Effort = "custom", "future"
		c.Env = append(c.Env, "CUSTOM=1")
		h, err := New(c)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		if err = h.Start(t.Context()); err != nil {
			t.Fatal(name, err)
		}
		if caps := h.Capabilities(); caps.Model != c.Model || caps.Effort != c.Effort {
			t.Fatal(caps)
		}
		if name == "codex" && h.Send("test") != ErrRejected {
			t.Fatal("provider rejection lost")
		}
	}
}

func TestHarnessContractStartup(t *testing.T) {
	c := fake(t, "codex")
	h, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	if h.Close() != nil || h.Start(t.Context()) != ErrBusy {
		t.Fatal(h.Status())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.Started = func(int) error { cancel(); return nil }
	h, err = New(c)
	if err != nil {
		t.Fatal(err)
	}
	if h.Start(ctx) != context.Canceled || h.Close() != nil || h.Status().State != "closed" {
		t.Fatal(h.Status())
	}
}

func TestHarnessContractCompletion(t *testing.T) {
	c := fake(t, "claude")
	c.Iteration = true
	h, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err = h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = h.Send("message"); err != nil {
		t.Fatal(err)
	}
	for event := range h.Events() {
		if event.Kind == "done" {
			break
		}
	}
	st := h.Status()
	if !st.Accepted || st.RequestID != "" || st.Outcome != "end_turn" || h.Send("late") != ErrBusy {
		t.Fatal(st)
	}
}

func TestHarnessContractStatusDuringClose(t *testing.T) {
	for range 500 {
		s := &Session{
			life: lifecycle{state: "running"}, turn: "active",
			permissions: map[string]approval{"pending": {}},
			events:      make(chan Event, 1), done: make(chan struct{}),
		}
		// Mirror the wire reader finishing an active turn on process exit.
		go func() {
			s.mu.Lock()
			s.finish("error", "disconnected")
			s.mu.Unlock()
			close(s.done)
		}()
		for {
			st := s.Status()
			if st.State != "closed" {
				runtime.Gosched()
				continue
			}
			if st.RequestID != "" || len(st.Permissions) != 0 || st.Outcome != "disconnected" {
				t.Fatalf("inconsistent status after close: %+v", st)
			}
			break
		}
	}
}
