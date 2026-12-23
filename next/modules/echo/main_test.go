package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
)

func TestResetAndMalformedEvents(t *testing.T) {
	t.Parallel()
	ack, err := greet(t.Context(), moduleproto.Event{ID: "42", Reset: true})
	if err != nil || ack.ID != "42" {
		t.Fatal(ack, err)
	}
	for _, event := range []moduleproto.Event{
		{Reset: true},
		{ID: "43", Name: "core.agent.created", Data: []byte("{}")},
		{ID: "44", Name: "core.agent.removed", Data: []byte(`{"name":"alice"}`)},
	} {
		if ack, err := greet(t.Context(), event); err == nil || ack.ID != "" {
			t.Fatalf("acknowledged malformed event %+v", event)
		}
	}
}

type mailbox struct {
	moduleproto.Client
	keys []string
}

func (m *mailbox) Call(_ context.Context, method string, params, _ any) error {
	if method != "core.mail.send" {
		return errors.New("unexpected method")
	}
	m.keys = append(m.keys, params.(map[string]any)["key"].(string))
	if len(m.keys) == 1 {
		return errors.New("lost response")
	}
	return nil
}

func TestRetryAfterLostMailResponse(t *testing.T) {
	t.Parallel()
	m := new(mailbox)
	event := moduleproto.Event{ID: "123", Name: "core.agent.created", Data: []byte(`{"name":"alice"}`)}
	if ack, err := deliver(t.Context(), m, event); err == nil || ack.ID != "" {
		t.Fatal("acknowledged before mail succeeded")
	}
	if ack, err := deliver(t.Context(), m, event); err != nil || ack.ID != event.ID {
		t.Fatal(ack, err)
	}
	if !slices.Equal(m.keys, []string{event.ID, event.ID}) {
		t.Fatal("mail keys", m.keys)
	}
}

func TestCount(t *testing.T) {
	result, err := count(t.Context(), countParams{Steps: 3})
	if err != nil || result.Count != 3 {
		t.Fatal(result, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = count(ctx, countParams{Steps: 3, DelayMS: 1000}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestMainRejectsMissingCredentials(t *testing.T) {
	if os.Getenv("ECHO_TEST_MAIN") == "1" {
		main()
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMainRejectsMissingCredentials$")
	cmd.Env = append(os.Environ(), "ECHO_TEST_MAIN=1", moduleproto.SocketEnv+"=", moduleproto.TokenEnv+"=")
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "invalid module configuration") {
		t.Fatalf("echo: %q, %v", out, err)
	}
}

func TestCountLimits(t *testing.T) {
	for _, p := range []countParams{{}, {Steps: 10001}, {Steps: 1, DelayMS: -1}, {Steps: 1, DelayMS: 60001}} {
		if _, err := count(t.Context(), p); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
	got, err := count(t.Context(), countParams{Steps: 10000})
	if err != nil || got.Count != 10000 {
		t.Fatal(got, err)
	}
}
