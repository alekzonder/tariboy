package modkit

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modproto"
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

func TestStrictHandoverRoundTrip(t *testing.T) {
	// The synthetic grant mutates the shared allowlist. Keep this test sequential.
	const name, table = "synthetic", "example"
	if _, exists := store.LegacyModuleTables[name]; exists {
		t.Fatal("synthetic grant would replace a real module")
	}
	store.LegacyModuleTables[name] = []string{table}
	t.Cleanup(func() { delete(store.LegacyModuleTables, name) })
	st := storetest.Open(t)
	if _, err := st.DB.Exec(`CREATE TABLE example (id INTEGER PRIMARY KEY AUTOINCREMENT, cost REAL, note TEXT)`); err != nil {
		t.Fatal(err)
	}
	const last = 1<<53 + 1
	want := []map[string]any{
		{"id": json.Number("1"), "cost": json.Number("0.10000000000000002"), "note": "a\x00b�🦀"},
		{"id": json.Number("5"), "cost": nil, "note": "123"},
		{"id": json.Number("9007199254740993"), "cost": json.Number("-1.25"), "note": nil},
	}
	for _, row := range want {
		if _, err := st.DB.Exec("INSERT INTO example VALUES (?,?,?)", row["id"], row["cost"], row["note"]); err != nil {
			t.Fatal(err)
		}
	}
	start := func() *StrictHandover {
		reg := plugins.NewTokenRegistry(nil)
		token, err := reg.Mint(plugins.Identity{Name: name, Protocol: 2, Bundled: true, LegacyTables: []string{table}})
		if err != nil {
			t.Fatal(err)
		}
		api := moduleapi.New(moduleapi.Config{Tokens: reg, Handover: moduleapi.NewStoreHandover(st.DB, nil)})
		return strictClient(t, NewClient(serveUnix(t, api), token))
	}
	c := start()
	ctx := t.Context()
	first, err := c.Handover(ctx, table, 0, 1)
	if err != nil || !first.More || first.Next != 1 {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	if err := st.Compact(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Handover(ctx, table, first.Next, 1); !IsHandoverRestarted(err) {
		t.Fatalf("expected a restart after compaction, got %v", err)
	}
	var rows []map[string]any
	var after int64
	for i, row := range want {
		page, err := c.Handover(ctx, table, after, 1)
		if err != nil || page.Done || page.More != (i < len(want)-1) || strconv.FormatInt(page.Next, 10) != row["id"].(json.Number).String() {
			t.Fatalf("page %d = %+v, %v", i, page, err)
		}
		if (after == 0 && (page.Sequence == nil || *page.Sequence != last)) || (after != 0 && page.Sequence != nil) {
			t.Fatalf("page %d has wrong sequence", i)
		}
		rows = append(rows, page.Rows...)
		after = page.Next
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("rows = %#v", rows)
	}
	empty, err := c.Handover(ctx, table, after, 1)
	if err != nil || empty.Rows == nil || len(empty.Rows) != 0 || empty.More || empty.Done || empty.Next != last {
		t.Fatalf("empty page = %+v, %v", empty, err)
	}
	var ce *CoreError
	if _, err := c.Handover(ctx, "other", 0, 1); !errors.As(err, &ce) || ce.Status != 403 || ce.Code != "forbidden" || strings.Contains(err.Error(), "other") {
		t.Fatalf("expected a sanitized denial, got %v", err)
	}
	if err := c.HandoverDone(ctx, table); err != nil {
		t.Fatal(err)
	}
	c = start()
	if err := c.HandoverDone(ctx, table); err != nil {
		t.Fatal(err)
	}
	if page, err := c.Handover(ctx, table, 0, 1); err != nil || !page.Done || len(page.Rows) != 0 {
		t.Fatalf("completed page = %+v, %v", page, err)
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
