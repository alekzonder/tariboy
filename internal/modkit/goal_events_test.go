package modkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	"github.com/alekzonder/tariboy/internal/modproto"
)

func evidenceClient(t *testing.T, status int, body string, interrupted bool) *Client {
	t.Helper()
	sock := serveUnix(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if interrupted {
			w.Header().Set("Content-Length", fmt.Sprint(len(body)+1))
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	return NewClient(sock, "token")
}

func TestEventsReplyComplete(t *testing.T) {
	t.Parallel()
	const first = `{"seq":5,"type":"agent.changed","agent":"a","ts":"2026-12-13T00:00:00Z","data":{"n":3}}`
	const second = `{"seq":9007199254740993,"type":"agent.config_changed","agent":"a","ts":"2026-12-13T00:00:00Z","data":{"field":"goal_enabled","enabled":false,"goal_config_revision":9007199254740993}}`
	page := func(rows string) string { return `{"ok":true,"result":{"events":[` + rows + `]}}` }
	read := func(status int, body string, interrupted bool) ([]modproto.Event, error) {
		return evidenceClient(t, status, body, interrupted).Events(t.Context(), 4, nil, 0)
	}
	events, err := read(200, page(first+","+second), false)
	if err != nil || len(events) != 2 || events[0].Data["n"] != float64(3) ||
		events[1].Seq != 1<<53+1 || events[1].Data["goal_config_revision"] != json.Number("9007199254740993") ||
		events[1].Data["enabled"] != false {
		t.Errorf("valid page = %#v, %v", events, err)
	}
	if empty, err := read(200, page(""), false); err != nil || empty == nil || len(empty) != 0 {
		t.Errorf("explicit empty = %#v, %v", empty, err)
	}
	for _, body := range []string{
		`{}`, `{"ok":true}`, `{"ok":true,"result":{}}`, `{"ok":true,"result":{"events":null}}`,
		`{"ok":true,"result":{"events":[],"events":[]}}`, `{"ok":true,"result":{"events":[]},"result":{"events":[]}}`,
		`{"ok":true,"ok":true,"result":{"events":[]}}`, `{"ok":false,"result":{"events":[]}}`,
		`{"ok":true,"result":{"events":[]},"error":null}`, page("") + "{}", page("") + "!", page("null"),
		page(first + "," + first), page(second + "," + first), page(first + ",null"),
		page(strings.Replace(first, `"seq":5,`, "", 1)), page(strings.Replace(first, `"type":"agent.changed",`, "", 1)),
		page(strings.Replace(first, `"ts":"2026-12-13T00:00:00Z",`, "", 1)), page(strings.Replace(first, `"agent":"a",`, "", 1)),
		page(strings.Replace(first, `"agent":"a"`, `"agent":null`, 1)),
		page(strings.Replace(first, "2026-12-13T00:00:00Z", "not-a-time", 1)),
		page(strings.Replace(second, `"enabled":false,`, "", 1)),
		page(strings.Replace(second, `"enabled":false`, `"enabled":"false"`, 1)),
		page(strings.Replace(second, `"goal_enabled"`, `"other"`, 1)),
		page(strings.Replace(second, `"goal_config_revision":9007199254740993`, `"goal_config_revision":"1"`, 1)),
		page(strings.Replace(first, `"seq":5`, `"seq":6,"s\u0065q":5`, 1)),
		page(strings.Replace(second, `"enabled":false`, `"enabled":true,"enabled":false`, 1)),
		page(strings.Replace(second, `"goal_config_revision":`, `"goal_config_revision":4,"goal_config_revision":`, 1)),
	} {
		if got, err := read(200, body, false); err == nil || got != nil {
			t.Errorf("accepted %s", body)
		}
	}
	for _, seq := range []string{`null`, `"5"`, `0`, `-1`, `4`, `5.0`, `5e0`, `9223372036854775808`} {
		if got, err := read(200, page(strings.Replace(first, `"seq":5`, `"seq":`+seq, 1)), false); err == nil || got != nil {
			t.Errorf("accepted seq %s", seq)
		}
	}
	for _, status := range []int{200, 206} {
		if got, err := read(status, page(""), status == 200); err == nil || got != nil {
			t.Errorf("accepted incomplete HTTP %d", status)
		}
	}
}

func TestGoalRetentionReply(t *testing.T) {
	t.Parallel()
	const valid = `{"ok":false,"error":{"code":"cursor_expired","message":"old","details":{"first_seq":9007199254740993}}}`
	read := func(status int, body string, interrupted bool) error {
		_, err := evidenceClient(t, status, body, interrupted).Events(t.Context(), 0, nil, 0)
		return err
	}
	err := read(410, valid, false)
	var ce *CoreError
	if !IsCursorExpired(err) || !errors.As(err, &ce) || ce.FirstSeq != 1<<53+1 || ce.Msg != "old" || ce.Details["first_seq"] == nil {
		t.Errorf("expiry = %#v", err)
	}
	invalid := []string{
		valid + "{}", valid + "!", strings.TrimSuffix(valid, "}"),
		strings.Replace(valid, `"ok":false`, `"ok":true`, 1),
		strings.Replace(valid, `"ok":false,`, "", 1), strings.Replace(valid, `"message":"old",`, "", 1),
		strings.Replace(valid, `"ok":false`, `"ok":false,"result":null`, 1),
		strings.Replace(valid, `"ok":false`, `"ok":false,"ok":false`, 1),
		strings.Replace(valid, `"code":`, `"code":"other","code":`, 1),
		strings.Replace(valid, `"details":`, `"details":{},"details":`, 1),
		strings.Replace(valid, `"first_seq":`, `"first_seq":1,"first_seq":`, 1),
		strings.Replace(valid, `"first_seq":9007199254740993`, "", 1),
		strings.Replace(valid, `cursor_expired`, `bad_request`, 1),
	}
	for _, n := range []string{`null`, `"5"`, `0`, `-1`, `1.5`, `1e1`, `9223372036854775808`} {
		invalid = append(invalid, strings.Replace(valid, "9007199254740993", n, 1))
	}
	for _, body := range invalid {
		if err := read(410, body, false); err == nil || IsCursorExpired(err) {
			t.Errorf("accepted expiry %s", body)
		}
	}
	for _, status := range []int{410, 409} {
		if err := read(status, valid, status == 410); err == nil || IsCursorExpired(err) {
			t.Errorf("accepted incomplete/wrong status %d", status)
		}
	}
}

func TestGoalRegistryEvidence(t *testing.T) {
	t.Parallel()
	want := modproto.AgentView{Name: "alice", Incarnation: strings.Repeat("a", 32), GoalConfigRevision: 1<<53 + 1}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	client := func(status int, body string, interrupted bool) *Client {
		t.Helper()
		c, err := NewStrictGoalReader(evidenceClient(t, status, body, interrupted))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	envelope := func(value string) string { return `{"ok":true,"result":` + value + `}` }
	list := func(rows string) string { return envelope("[" + rows + "]") }
	if rows, err := client(200, list(valid), false).Agents(t.Context()); err != nil || len(rows) != 1 || rows[0] != want {
		t.Fatalf("valid list = %#v,%v", rows, err)
	}
	if got, err := client(200, envelope(valid), false).Agent(t.Context(), "alice"); err != nil || got != want {
		t.Fatalf("valid view = %#v,%v", got, err)
	}
	if _, err := client(200, envelope(valid), false).Agent(t.Context(), "other"); err == nil {
		t.Error("accepted a different agent")
	}
	bad := []string{"null", "{}", strings.Replace(valid, "alice", "ALICE", 1),
		strings.Replace(valid, want.Incarnation, "bad", 1), strings.Replace(valid, `"event_after":0`, `"event_after":-1`, 1),
		strings.Replace(valid, `"enabled":false`, `"enabled":"false"`, 1),
		strings.Replace(valid, `"goal_enabled":false`, `"goal_enabled":true,"GOAL_ENABLED":false`, 1),
		strings.Replace(valid, "9007199254740993", "9223372036854775808", 1)}
	for _, field := range []string{
		`"name":"alice"`, `"incarnation":"` + want.Incarnation + `"`, `"event_after":0`,
		`"goal_config_revision":9007199254740993`, `"enabled":false`, `"goal_enabled":false`,
	} {
		key, _, _ := strings.Cut(field, ":")
		bad = append(bad, strings.Replace(valid, field+",", "", 1), strings.Replace(valid, field, key+":null", 1), strings.Replace(valid, field, field+","+field, 1))
	}
	for _, row := range bad {
		if views, err := client(200, list(row), false).Agents(t.Context()); err == nil || views != nil {
			t.Errorf("accepted list row %s", row)
		}
		if got, err := client(200, envelope(row), false).Agent(t.Context(), "alice"); err == nil || got != (modproto.AgentView{}) {
			t.Errorf("accepted row %s", row)
		}
	}
	for _, body := range []string{
		list(valid + ",null"), list("") + "{}", envelope("null"),
		list(valid + "," + strings.Replace(valid, want.Incarnation, strings.Repeat("b", 32), 1)),
		list(valid + "," + strings.Replace(valid, "alice", "bob", 1)),
	} {
		if views, err := client(200, body, false).Agents(t.Context()); err == nil || views != nil {
			t.Errorf("accepted %s", body)
		}
	}
	for _, status := range []int{200, 206} {
		if views, err := client(status, list(""), status == 200).Agents(t.Context()); err == nil || views != nil {
			t.Errorf("accepted incomplete HTTP %d", status)
		}
	}
	const missing = `{"ok":false,"error":{"code":"not_found","message":"gone"}}`
	for _, body := range []string{missing, strings.Replace(missing, `"ok":false`, `"ok":true`, 1), strings.Replace(missing, `"code":`, `"code":"other","code":`, 1)} {
		if _, err := client(404, body, body == missing).Agent(t.Context(), "alice"); err == nil || IsNotFound(err) {
			t.Errorf("accepted ambiguous absence %s", body)
		}
	}
	base := evidenceClient(t, 200, list(`{"name":"alice"}`), false)
	strict, err := NewStrictGoalReader(base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strict.Agents(t.Context()); err == nil {
		t.Error("accepted unversioned list")
	}
	if _, err := base.Agents(t.Context()); err != nil {
		t.Errorf("mutated shared client: %v", err)
	}
	if _, err := NewStrictGoalReader(nil); err == nil {
		t.Error("accepted nil core")
	}
}

func TestGoalRegistryCompleteStore(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	agents := agent.NewStore(st)
	tokens := plugins.NewTokenRegistry(nil)
	token, err := tokens.Mint(plugins.Identity{Name: "tasks", Protocol: modproto.ProtocolV2, Permissions: []string{modproto.PermAgentsRead}})
	if err != nil {
		t.Fatal(err)
	}
	api := moduleapi.New(moduleapi.Config{Tokens: tokens, Agents: moduleapi.NewStoreReader(agents, nil), Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	t.Cleanup(api.StopOperations)
	client, err := NewStrictGoalReader(NewClient(serveUnix(t, api), token))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if views, err := client.Agents(ctx); err != nil || views == nil || len(views) != 0 {
		t.Fatalf("empty registry = %#v, %v", views, err)
	}
	if _, err := client.Agent(ctx, "missing"); !IsNotFound(err) {
		t.Fatalf("missing agent = %v", err)
	}
	for _, name := range []string{"alice", "bob"} {
		if err := agents.Create(agent.Agent{Name: name, Enabled: name == "alice"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`UPDATE agents SET goal_config_revision=9007199254740993 WHERE name='bob'`); err != nil {
		t.Fatal(err)
	}
	views, err := client.Agents(ctx)
	if err != nil || len(views) != 2 {
		t.Fatalf("registry = %#v, %v", views, err)
	}
	for i, name := range []string{"alice", "bob"} {
		a, err := agents.Get(name)
		if err != nil || views[i] != a.ModuleView() || views[i].Enabled != (i == 0) {
			t.Fatalf("%s = %#v, expected %+v, %v", name, views[i], a.ModuleView(), err)
		}
	}
	// The second row fails during iteration. A reader that drops rows.Err
	// would mistake the prefix for the entire live registry.
	if _, err := st.DB.Exec(`ALTER TABLE agent_identities RENAME TO originals;
 CREATE VIEW agent_identities AS SELECT name, incarnation,
   CASE WHEN name='bob' THEN abs(-9223372036854775808) ELSE event_after END AS event_after
   FROM originals`); err != nil {
		t.Fatal(err)
	}
	if prefix, err := agents.List(); err == nil || len(prefix) != 1 || prefix[0].Name != "alice" {
		t.Fatalf("expected one row before SQL error, got %v, %v", prefix, err)
	}
	if got, err := client.Agents(ctx); err == nil || got != nil {
		t.Fatalf("iteration failure = %#v, %v", got, err)
	}
	if _, err := st.DB.Exec(`DROP VIEW agent_identities; ALTER TABLE originals RENAME TO agent_identities; DELETE FROM agent_identities WHERE name='bob'`); err != nil {
		t.Fatal(err)
	}
	if got, err := client.Agents(ctx); err == nil || got != nil {
		t.Fatalf("missing identity = %#v, %v", got, err)
	}
	if _, err := client.Agent(ctx, "bob"); err == nil || IsNotFound(err) {
		t.Fatalf("agent without identity = %v", err)
	}
}

func TestGoalRegistryRestoreRevision(t *testing.T) {
	t.Parallel()
	view := modproto.AgentView{Name: "worker", Incarnation: strings.Repeat("a", 32), GoalConfigRevision: 1<<53 + 1}
	b, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	withRevision := func(s string) string { return string(b[:len(b)-1]) + `,"restore_revision":` + s + "}" }
	for _, n := range []string{"0", "9007199254740993"} {
		var got modproto.AgentView
		if err := decodeGoalView([]byte(withRevision(n)), &got); err != nil {
			t.Errorf("rejected baseline %s: %v", n, err)
		}
	}
	for _, bad := range []string{"null", "-1", "1.5", "1e2", "9007199254740994", `"1"`, `0,"restore_revision":0`, `0,"RESTORE_REVISION":0`} {
		if decodeGoalView([]byte(withRevision(bad)), new(modproto.AgentView)) == nil {
			t.Errorf("accepted invalid baseline %s", bad)
		}
	}
	if decodeGoalView([]byte(strings.Replace(withRevision("0"), `"enabled":false,`, "", 1)), new(modproto.AgentView)) == nil {
		t.Error("optional revision replaced required enabled field")
	}
}
