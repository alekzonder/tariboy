package modkit

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const goalReplyTestLetter = `{"id":"m-1","from":"system:goal","to":"agent:worker","kind":"task.goal","instant_state":""}`

func TestClientMailConfirmation(t *testing.T) {
	t.Parallel()
	const letter = goalReplyTestLetter
	const sent = `{"ok":true,"result":{"letters":[` + letter + `]}}`
	const closed = `{"ok":true,"result":{"closed":0}}`
	for _, op := range []string{"send", "close"} {
		t.Run(op, func(t *testing.T) {
			call := func(status int, body string) (int, error) {
				t.Helper()
				return callMailReply(t, op, status, body)
			}
			valid, want := sent, 1
			if op == "close" {
				valid, want = closed, 0
			}
			if n, err := call(200, valid); err != nil || n != want {
				t.Fatalf("valid: %d %v", n, err)
			}
			if _, err := call(0, ""); !IsUnreachable(err) {
				t.Fatalf("lost response: %v", err)
			}
			for _, status := range []int{201, 204, 307} {
				if _, err := call(status, valid); err == nil {
					t.Errorf("accepted status %d", status)
				}
			}
			var ce *CoreError
			if _, err := call(409, `{"ok":false,"error":{"code":"agent_removing","message":"busy"}}`); !errors.As(err, &ce) || ce.Code != "agent_removing" || IsUnreachable(err) {
				t.Errorf("conflict: %v", err)
			}
			invalid := []string{"", "null", "{}", `{"ok":true}`, `{"ok":true,"result":null}`, `{"ok":true,"result":{}}`,
				valid[:len(valid)-1], valid + "{}", valid + "!", strings.Replace(valid, "true", "false", 1),
				strings.Replace(valid, `"ok":true,`, "", 1), `{"ok":false,` + valid[1:], `{"result":{},` + valid[1:], `{"error":null,` + valid[1:]}
			if op == "close" {
				if n, err := call(200, strings.Replace(closed, "0", "3", 1)); n != 3 || err != nil {
					t.Fatalf("positive count: %d %v", n, err)
				}
				for _, v := range []string{"null", "-1", "3.0", "1e0", `"0"`, "false", "99999999999999999999999", `1,"closed":0`} {
					invalid = append(invalid, strings.Replace(closed, "0", v, 1))
				}
			} else {
				for _, v := range []string{"null", "[]", "[null]", "[{}]", "[" + letter + "," + letter + "]"} {
					invalid = append(invalid, strings.Replace(sent, "["+letter+"]", v, 1))
				}
				invalid = append(invalid, strings.Replace(sent, `"letters":`, `"letters":[],"letters":`, 1))
				invalid = append(invalid, strings.Replace(sent, "m-1", "\xff", 1), strings.Replace(sent, "m-1", `\ud800`, 1))
				for _, part := range []string{"m-1", "system:goal", "agent:worker", "task.goal"} {
					invalid = append(invalid, strings.Replace(sent, part, "", 1))
				}
				for _, key := range []string{"id", "ID", "from", "to", "kind"} {
					invalid = append(invalid, strings.Replace(sent, letter, `{"`+key+`":"other",`+letter[1:], 1))
				}
			}
			for _, v := range invalid {
				if n, err := call(200, v); err == nil || n != 0 {
					t.Errorf("accepted %q: %d %v", v, n, err)
				}
			}
		})
	}
}

func callMailReply(t *testing.T, op string, status int, body string) (int, error) {
	t.Helper()
	var calls atomic.Int32
	socket := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if status == 0 {
			panic(http.ErrAbortHandler)
		}
		if status == 307 {
			w.Header().Set("Location", "/again")
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer func() {
		if calls.Load() != 1 {
			t.Errorf("attempts=%d", calls.Load())
		}
	}()
	client := NewClient(socket, "token")
	if op == "close" {
		return client.CloseMail(t.Context(), modproto.MailCloseRequest{})
	}
	req := modproto.MailSendRequest{From: "system:goal", To: "agent:worker", Kind: "task.goal", IfGoal: &modproto.GoalMailCondition{Incarnation: "0123456789abcdef0123456789abcdef"}}
	out, err := client.SendMail(t.Context(), req)
	return len(out.Letters), err
}

func TestClientMailConfirmationInboxFull(t *testing.T) {
	t.Parallel()
	const letter = goalReplyTestLetter
	dead := `{"ok":false,"error":{"code":"inbox_full","message":"full","details":{"letter":{"dead_at":"2026-12-13T00:00:00Z","dead_reason":"queue_limit",` + letter[1:] + `}}}`

	if _, err := callMailReply(t, "send", 409, dead); err == nil {
		t.Fatal("missing inbox_full error")
	} else if l, ok := InboxFullLetter(err); !ok || l.ID != "m-1" {
		t.Fatalf("dead: %v", err)
	}
	for _, v := range []string{strings.Replace(dead, "false", "true", 1), strings.Replace(dead, "agent:worker", "agent:other", 1),
		strings.Replace(dead, "queue_limit", "attempts", 1), strings.Replace(dead, `"message":"full",`, "", 1),
		strings.Replace(dead, "2026-12-13T00:00:00Z", "", 1), strings.Replace(dead, `"letter":`, `"letter":null,"letter":`, 1),
		strings.Replace(dead, `"id":`, `"id":null,"id":`, 1), dead + "{}", `{"ok":false,"error":{"code":"inbox_full","message":"full","details":{"letter":null}}}`} {
		if _, err := callMailReply(t, "send", 409, v); err == nil {
			t.Errorf("accepted %s", v)
		} else if _, ok := InboxFullLetter(err); ok {
			t.Errorf("accepted dead letter: %s", v)
		}
	}
}
