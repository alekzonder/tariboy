package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	mail "github.com/alekzonder/tariboy/next/libs/mailkit"
)

type endpoint struct{}

func (endpoint) Call(ctx context.Context, method string, params, result any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	switch method {
	case "core.mail.current":
		if string(body) != "{}" {
			return json.Unmarshal([]byte("[]"), result)
		}
		return json.Unmarshal([]byte(`[{"id":7,"text":"hello","status":"pending"},{"id":8,"status":"notice"}]`), result)
	case "core.mail.send":
		if string(body) != `{"to":["agent:b"],"text":"hello"}` {
			return fmt.Errorf("unexpected params %s", body)
		}
		return json.Unmarshal([]byte(`[{"id":7,"text":"hello"}]`), result)
	case "core.mail.list":
		return json.Unmarshal([]byte(`[{"id":7,"text":"hello"}]`), result)
	case "core.mail.reply":
		if string(body) != `{"id":7,"text":"yes"}` {
			return fmt.Errorf("unexpected params %s", body)
		}
		return json.Unmarshal([]byte(`{"id":8,"text":"yes"}`), result)
	case "core.mail.ack":
		if string(body) != `{"id":8}` {
			return fmt.Errorf("unexpected params %s", body)
		}
		return json.Unmarshal([]byte(`{"id":8,"read":true}`), result)
	case "core.mail.read":
		return fmt.Errorf("access denied")
	}
	return fmt.Errorf("unexpected method %s", method)
}

func TestRun(t *testing.T) {
	for _, tc := range []struct {
		args string
		json bool
		want string
		code int
	}{
		{"send --to agent:b --text -", true, `"id":7`, 0},
		{"current", false, "tmail reply 7", 0},
		{"current", false, "tmail ack 8", 0},
		{"current", true, `"id":7`, 0},
		{"inbox", false, "hello", 0},
		{"reply 7 yes", false, "yes", 0},
		{"read 7", false, "access denied", 1},
		{"--help", false, "tmail", 0},
		{"read abc", false, "id", 2},
		{"--json ack 8", false, `"read":true`, 0},
		{"inbox --after -1", false, "tmail", 2},
		{"send --to agent:a,b --text hello", false, "invalid recipient", 2},
		{"send --to agent:a --text hello --notice --deadline 2030-01-01T10:00:00Z", false, "deadline", 2},
		{"send --to agent:b", false, "text required", 1},
		{"send --help", false, "tmail", 0},
		{"unknown", false, "tmail", 2},
	} {
		var out, stderr bytes.Buffer
		env := func(k string) string {
			if k == "TMAIL_FORMAT" && tc.json {
				return "json"
			}
			return ""
		}
		code := Run(t.Context(), mail.Client{RPC: endpoint{}}, strings.Fields(tc.args), strings.NewReader("hello"), &out, &stderr, env)
		if code != tc.code || !strings.Contains(out.String()+stderr.String(), tc.want) || tc.json && !json.Valid(out.Bytes()) {
			t.Errorf("%s: %d %s %s", tc.args, code, out.String(), stderr.String())
		}
	}
}

func TestTerminalControls(t *testing.T) {
	l := mail.Letter{Subject: "\033[2J", Text: "hello\nworld\033[1A"}
	var out bytes.Buffer
	if err := render(&out, l, false); err != nil || strings.Contains(out.String(), "\033") || !strings.Contains(out.String(), "hello\nworld") {
		t.Fatal(out.String(), err)
	}
	out.Reset()
	var got mail.Letter
	if err := render(&out, l, true); err != nil || json.Unmarshal(out.Bytes(), &got) != nil || got != l {
		t.Fatal(got, err)
	}
}
