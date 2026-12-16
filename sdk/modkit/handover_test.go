package modkit

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const donePage = `{"ok":true,"result":{"rows":[],"done":true,"next":0,"more":false}}`

func handoverReply(t *testing.T, status int, body string) *StrictHandover {
	t.Helper()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			t.Error("followed redirect")
			io.WriteString(w, donePage)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sentinel" {
			t.Error("missing module token")
		}
		if status/100 == 3 {
			w.Header().Set("Location", "/other")
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	return strictClient(t, NewClient(sock, "sentinel"))
}

func TestStrictHandoverIncomplete(t *testing.T) {
	t.Parallel()
	c := handoverReply(t, 200, `{"ok":true,"result":{"rows":[{"id":1}],"done":false,"next":1}}`)
	if page, err := c.Handover(t.Context(), "example", 0, 1); err == nil {
		t.Errorf("missing more ended the pass with more=%t", page.More)
	}
	if err := handoverReply(t, 200, `{"ok":true}`).HandoverDone(t.Context(), "example"); err == nil {
		t.Error("accepted an acknowledgement without a result")
	}
}

func TestStrictHandoverError(t *testing.T) {
	t.Parallel()
	const conflict = `{"ok":false,"error":{"code":"handover_restarted","message":"sentinel","details":{"key":"sentinel"}}}`
	for _, after := range []int64{0, 3} {
		c := handoverReply(t, 409, conflict)
		_, err := c.Handover(t.Context(), "example", after, 1)
		var ce *CoreError
		if !errors.As(err, &ce) || !IsHandoverRestarted(err) || strings.Contains(err.Error(), "sentinel") || ce.Details != nil {
			t.Errorf("expected a sanitized restart on page after %d", after)
		}
	}
	for name, body := range map[string]string{
		"missing flag":     strings.Replace(conflict, `"ok":false,`, "", 1),
		"true flag":        strings.Replace(conflict, "false", "true", 1),
		"null flag":        strings.Replace(conflict, "false", "null", 1),
		"mixed":            strings.Replace(conflict, `"error"`, `"result":null,"error"`, 1),
		"case":             strings.Replace(conflict, "code", "Code", 1),
		"duplicate":        strings.Replace(conflict, `"code"`, `"code":"other","code"`, 1),
		"duplicate detail": strings.Replace(conflict, `"key"`, `"key":1,"key"`, 1),
		"blank":            strings.Replace(conflict, "sentinel", " ", 1),
		"missing message":  strings.Replace(conflict, `"message":"sentinel",`, "", 1),
		"deep details":     strings.Replace(conflict, `"key":"sentinel"`, `"key":`+strings.Repeat("[", 10000)+strings.Repeat("]", 10000), 1),
		"bad details":      strings.Replace(conflict, `{"key":"sentinel"}`, "null", 1),
		"bad code":         strings.Replace(conflict, "handover_restarted", "sentinel", 1),
		"unicode":          strings.Replace(conflict, "sentinel", `\udc01`, 1),
		"trailing":         conflict + " null",
		"oversized":        conflict + strings.Repeat(" ", maxErrorBody),
	} {
		t.Run(name, func(t *testing.T) { rejectHandover(t, 409, body) })
	}
	rejectHandover(t, 500, conflict)
}

func rejectHandover(t *testing.T, status int, body string) {
	t.Helper()
	c := handoverReply(t, status, body)
	page, err := c.Handover(t.Context(), "example", 2, 1)
	if !reflect.DeepEqual(page, modproto.HandoverResponse{}) {
		t.Error("returned a partial page")
	}
	for method, err := range map[string]error{"GET": err, "POST": c.HandoverDone(t.Context(), "example")} {
		var ce *CoreError
		if err == nil || errors.As(err, &ce) || strings.Contains(err.Error(), "sentinel") {
			t.Errorf("%s: expected a sanitized protocol error", method)
		}
	}
}

func TestStrictHandoverWire(t *testing.T) {
	t.Parallel()
	for _, status := range []int{302, 307, 206} {
		t.Run(strconv.Itoa(status), func(t *testing.T) { rejectHandover(t, status, donePage) })
	}
	const good = `{"ok":true,"result":{"rows":[{"value":"sentinel"}],"next":3,"more":false,"done":false}}`
	for name, body := range map[string]string{
		"duplicate column":   strings.Replace(good, `"value"`, `"val\u0075e":null,"value"`, 1),
		"aliased column":     strings.Replace(good, `"value"`, `"Value":null,"value"`, 1),
		"null row":           strings.Replace(good, `{"value":"sentinel"}`, "null", 1),
		"bad cell":           strings.Replace(good, `"sentinel"`, "true", 1),
		"bad utf8":           strings.Replace(good, "sentinel", "\xff", 1),
		"high surrogate":     strings.Replace(good, "sentinel", `\ud800`, 1),
		"low surrogate":      strings.Replace(good, "sentinel", `\uDFFF`, 1),
		"wrong pair":         strings.Replace(good, "sentinel", `\ud800\u0000`, 1),
		"duplicate field":    strings.Replace(good, `"next"`, `"next":1,"next"`, 1),
		"duplicate envelope": strings.Replace(good, `"ok"`, `"ok":false,"ok"`, 1),
		"mixed":              strings.Replace(good, `"ok"`, `"error":null,"ok"`, 1),
		"case":               strings.Replace(good, "rows", "Rows", 1),
		"stalled":            strings.Replace(good, "3", "2", 1),
		"trailing":           good + " false",
		"null more":          strings.Replace(good, "false", "null", 1),
		"null rows":          strings.Replace(donePage, "[]", "null", 1),
		"missing done":       strings.Replace(donePage, `"done":true,`, "", 1),
		"missing next":       strings.Replace(donePage, `"next":0,`, "", 1),
		"done with rows":     strings.Replace(donePage, "[]", `[{"id":1}]`, 1),
		"done with cursor":   strings.Replace(donePage, "0", "2", 1),
		"done with more":     strings.Replace(donePage, "false", "true", 1),
		"done with sequence": strings.Replace(donePage, `"next"`, `"sequence":0,"next"`, 1),
		"empty with more":    `{"ok":true,"result":{"rows":[],"next":2,"more":true,"done":false}}`,
		"empty moved":        `{"ok":true,"result":{"rows":[],"next":3,"more":false,"done":false}}`,
	} {
		t.Run(name, func(t *testing.T) { rejectHandover(t, 200, body) })
	}
	c := handoverReply(t, 200, strings.Replace(good, "sentinel", `�\uFFFD\ud83d\ude00\\ud800`, 1))
	page, err := c.Handover(t.Context(), "example", 2, 1)
	if err != nil || len(page.Rows) != 1 || page.Rows[0]["value"] != `��😀\ud800` {
		t.Error("valid replacement, surrogate pair or literal escape changed")
	}
	if c.HandoverDone(t.Context(), "example") == nil {
		t.Error("accepted an active page as an acknowledgement")
	}
}

func strictClient(t *testing.T, client *Client) *StrictHandover {
	t.Helper()
	env := Env{Core: client}
	h, err := NewStrictHandover(env.Core)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestStrictHandoverRequiresClient(t *testing.T) {
	t.Parallel()
	for _, core := range []Core{nil, (*Client)(nil), &Client{}, struct{ Core }{}} {
		if h, err := NewStrictHandover(core); h != nil || err == nil {
			t.Fatal("strict handover accepted a core without a client")
		}
	}
}

func TestStrictHandoverSplitUnicode(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"�🦀", `\uD800\udc00`, `\\ud800`} {
		body := `{"ok":true,"result":"` + value + `"}`
		if _, valid := readHandoverReply(iotest.OneByteReader(strings.NewReader(body))); !valid {
			t.Errorf("rejected valid text split across reads: %q", value)
		}
	}
	for _, value := range []string{"\xc2", `\udc00`, `\uD800\ud800`, `\ud800\\udc00`} {
		body := `{"ok":true,"result":"` + value + `"}`
		if _, valid := readHandoverReply(iotest.OneByteReader(strings.NewReader(body))); valid {
			t.Errorf("accepted invalid text split across reads: %q", value)
		}
	}
}
