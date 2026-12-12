package moduleapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/alekzonder/tariboy/internal/agent"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

func TestRuntimeRoute(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	var gotArgv []string
	var gotSocket bool
	fail := errors.New("disk on fire")
	a := New(Config{Tokens: reg, Log: quiet(), Runtime: func(name string, argv []string, sock bool) (modproto.RuntimeResponse, error) {
		gotArgv, gotSocket = argv, sock
		switch name {
		case "ghost":
			return modproto.RuntimeResponse{}, fmt.Errorf("agent %q: %w", name, agent.ErrNotFound)
		case "broken":
			return modproto.RuntimeResponse{}, fail
		}
		return modproto.RuntimeResponse{Cwd: "/w", Env: []string{"A=1"}, Argv: append([]string{"bash"}, argv...), AgentDir: "/a"}, nil
	}})
	tok, _ := reg.Mint(module(modproto.PermAgentsRuntime))
	denied, _ := reg.Mint(module(modproto.PermAgentsRead))

	rr := call(a, "POST", "/api/module/v1/agents/alice/runtime", tok, `{"argv":["ls","-l"],"tools_socket":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
	var env struct {
		Result modproto.RuntimeResponse `json:"result"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Result.Cwd != "/w" || env.Result.AgentDir != "/a" || len(env.Result.Argv) != 3 {
		t.Fatalf("result = %+v, %v", env.Result, err)
	}
	if len(gotArgv) != 2 || !gotSocket {
		t.Fatalf("runtime got argv=%v socket=%v", gotArgv, gotSocket)
	}
	cases := []struct {
		name, path, token, body string
		status                  int
		code                    string
	}{
		{"no permission", "alice", denied, `{"argv":["ls"]}`, 403, "forbidden"},
		{"unknown agent", "ghost", tok, `{"argv":["ls"]}`, 404, "not_found"},
		{"empty argv", "alice", tok, `{"argv":[]}`, 400, "bad_request"},
		{"failure", "broken", tok, `{"argv":["ls"]}`, 500, ""},
	}
	for _, c := range cases {
		rr := call(a, "POST", "/api/module/v1/agents/"+c.path+"/runtime", c.token, c.body)
		if rr.Code != c.status || (c.code != "" && errCode(t, rr) != c.code) {
			t.Errorf("%s: %d %s, want %d %s", c.name, rr.Code, rr.Body, c.status, c.code)
		}
	}
	if rr := call(a, "POST", "/api/module/v1/agents/alice/runtime", "", `{"argv":["ls"]}`); rr.Code != 401 {
		t.Errorf("no token: %d", rr.Code)
	}
}

// A launch that cannot be built answers 422 launch_failed with the cause as
// the message and the agent directory in the details.
func TestRuntimeRouteLaunchFailed(t *testing.T) {
	t.Parallel()
	reg := plugins.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Log: quiet(), Runtime: func(string, []string, bool) (modproto.RuntimeResponse, error) {
		return modproto.RuntimeResponse{}, fmt.Errorf("wrapped: %w", &modproto.LaunchError{AgentDir: "/agents/alice", Msg: "load agent secrets: no such table: secrets"})
	}})
	tok, _ := reg.Mint(module(modproto.PermAgentsRuntime))
	rr := call(a, "POST", "/api/module/v1/agents/alice/runtime", tok, `{"argv":["ls"]}`)
	var body struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusUnprocessableEntity || body.Error.Code != modproto.CodeLaunchFailed ||
		body.Error.Message != "load agent secrets: no such table: secrets" || body.Error.Details["agent_dir"] != "/agents/alice" {
		t.Fatalf("answer = %d %s", rr.Code, rr.Body)
	}
}

func handoverAPI(t *testing.T) (*API, *plugins.TokenRegistry) {
	t.Helper()
	st := storetest.Open(t)
	for _, k := range []string{"z", "a"} {
		if _, err := st.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, next_attempt_at)
			VALUES (?, 's', ?, 'alice', 'p', '2026-12-08T00:00:00Z')`, k, "r"+k); err != nil {
			t.Fatal(err)
		}
	}
	reg := plugins.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(st.DB, nil), Log: quiet()})
	return a, reg
}

func decodeHandover(t *testing.T, body []byte) (modproto.HandoverResponse, string) {
	t.Helper()
	var env struct {
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	var resp modproto.HandoverResponse
	if err := json.Unmarshal(env.Result, &resp); err != nil {
		t.Fatal(err)
	}
	return resp, string(env.Result)
}

func TestHandoverRoutes(t *testing.T) {
	t.Parallel()
	a, reg := handoverAPI(t)
	mint := func(name string, tables ...string) string {
		id := module()
		id.Name, id.LegacyTables = name, tables
		tok, _ := reg.Mint(id)
		return tok
	}
	tok := mint("scripts", "script_result_outbox", "agents", "sqlite_sequence")
	const path = "/api/module/v1/handover/script_result_outbox"

	rr := call(a, "GET", path, tok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", rr.Code, rr.Body)
	}
	resp, _ := decodeHandover(t, rr.Body.Bytes())
	if resp.Done || len(resp.Rows) != 2 || resp.Rows[0]["idempotency_key"] != "z" || resp.Rows[1]["idempotency_key"] != "a" {
		t.Fatalf("rows = %+v, want both rows once, in rowid order", resp)
	}

	for i := 0; i < 2; i++ {
		if rr := call(a, "POST", path+"/done", tok, ""); rr.Code != http.StatusOK {
			t.Fatalf("done #%d = %d %s", i, rr.Code, rr.Body)
		}
	}
	for _, q := range []string{"", "?after=7&include_sequence=1"} {
		rr := call(a, "GET", path+q, tok, "")
		resp, raw := decodeHandover(t, rr.Body.Bytes())
		if rr.Code != http.StatusOK || !resp.Done || raw != `{"rows":[],"done":true,"next":0,"more":false}` {
			t.Fatalf("after done %s = %d %s, want no rows and done", q, rr.Code, raw)
		}
	}

	// A table outside the token's legacy tables, outside the core's list for
	// the module, or a table of another module is 403.
	other := mint("scripts", "script_runs")
	foreign := mint("echo", "script_result_outbox")
	cases := []struct{ name, method, path, token string }{
		{"sequence without manifest entry", "GET", "/api/module/v1/handover/scripts?include_sequence=1", other},
		{"sequence of another module", "GET", path + "?include_sequence=1", foreign},
		{"sequence table", "GET", "/api/module/v1/handover/sqlite_sequence?include_sequence=1", tok},
		{"not in manifest", "GET", "/api/module/v1/handover/scripts", other},
		{"not in manifest done", "POST", "/api/module/v1/handover/scripts/done", other},
		{"not in core list", "GET", "/api/module/v1/handover/agents", tok},
		{"other module", "GET", path, foreign},
		{"other module done", "POST", path + "/done", foreign},
		{"injection", "GET", "/api/module/v1/handover/agents;DROP", tok},
	}
	for _, c := range cases {
		rr := call(a, c.method, c.path, c.token, "")
		if rr.Code != http.StatusForbidden || errCode(t, rr) != "forbidden" {
			t.Errorf("%s: %d %s, want 403 forbidden", c.name, rr.Code, rr.Body)
		}
	}
	if rr := call(a, "GET", path, "", ""); rr.Code != 401 {
		t.Errorf("no token: %d", rr.Code)
	}
	// A protocol 1 token is refused even with the table in its identity.
	v1, _ := reg.Mint(plugins.Identity{Name: "scripts", Protocol: 1, LegacyTables: []string{"script_result_outbox"}})
	if rr := call(a, "GET", path, v1, ""); rr.Code != 403 {
		t.Errorf("protocol 1 token: %d", rr.Code)
	}
}

func TestHandoverEmptyTableIsAnEmptyArray(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	reg := plugins.NewTokenRegistry(nil)
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(st.DB, nil), Log: quiet()})
	id := module()
	id.LegacyTables = []string{"scripts"}
	tok, _ := reg.Mint(id)
	rr := call(a, "GET", "/api/module/v1/handover/scripts", tok, "")
	_, raw := decodeHandover(t, rr.Body.Bytes())
	if raw != `{"rows":[],"done":false,"next":0,"more":false}` {
		t.Fatalf("result = %s", raw)
	}
}

// The handover route pages by rowid: after and limit select the page, next
// and more tell where the next one starts and whether it exists.
func TestHandoverRoutePages(t *testing.T) {
	t.Parallel()
	a, reg := handoverAPI(t)
	id := module()
	id.LegacyTables = []string{"script_result_outbox"}
	tok, _ := reg.Mint(id)
	const path = "/api/module/v1/handover/script_result_outbox"

	rr := call(a, "GET", path+"?limit=1", tok, "")
	first, _ := decodeHandover(t, rr.Body.Bytes())
	if rr.Code != http.StatusOK || len(first.Rows) != 1 || first.Rows[0]["idempotency_key"] != "z" || !first.More || first.Next == 0 {
		t.Fatalf("first page = %d %+v, want row z and more", rr.Code, first)
	}
	rr = call(a, "GET", path+"?limit=1&after="+strconv.FormatInt(first.Next, 10), tok, "")
	second, _ := decodeHandover(t, rr.Body.Bytes())
	if rr.Code != http.StatusOK || len(second.Rows) != 1 || second.Rows[0]["idempotency_key"] != "a" || second.More || second.Next <= first.Next {
		t.Fatalf("second page = %d %+v, want row a and no more", rr.Code, second)
	}
	rr = call(a, "GET", path, tok, "")
	all, _ := decodeHandover(t, rr.Body.Bytes())
	if len(all.Rows) != 2 || all.More || all.Next != second.Next {
		t.Fatalf("default page = %+v, want both rows", all)
	}
	for _, q := range []string{"?limit=0", "?limit=5001", "?limit=x", "?after=-1", "?after=x",
		"?include_sequence=-1", "?include_sequence=2", "?include_sequence=x"} {
		if rr := call(a, "GET", path+q, tok, ""); rr.Code != http.StatusBadRequest || errCode(t, rr) != "bad_request" {
			t.Errorf("%s: %d %s, want 400 bad_request", q, rr.Code, rr.Body)
		}
	}
	if rr := call(a, "GET", path+"?limit=5000", tok, ""); rr.Code != http.StatusOK {
		t.Errorf("limit=5000: %d %s", rr.Code, rr.Body)
	}
}

func TestOpenAPIDocumentsHandoverQuery(t *testing.T) {
	t.Parallel()
	raw, _ := json.Marshal(OpenAPI())
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct{ Name, In string } `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range doc.Paths["/api/module/v1/handover/{table}"]["get"].Parameters {
		if p.In == "query" {
			got[p.Name] = true
		}
	}
	for _, n := range []string{"after", "limit", "include_sequence"} {
		if !got[n] {
			t.Errorf("query parameter %s is not documented", n)
		}
	}
}

func TestHandoverSequencePage(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE scripts(id INTEGER PRIMARY KEY AUTOINCREMENT);
		CREATE TABLE module_handover(table_name TEXT)`)
	reg := plugins.NewTokenRegistry(nil)
	id := module()
	id.LegacyTables = []string{"scripts"}
	tok, _ := reg.Mint(id)
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(db, nil), Log: quiet()})
	const path = "/api/module/v1/handover/scripts"
	const query = "?limit=1&include_sequence=1"
	get := func(q string) modproto.HandoverResponse {
		t.Helper()
		rr := call(a, "GET", path+q, tok, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", q, rr.Code, rr.Body)
		}
		resp, _ := decodeHandover(t, rr.Body.Bytes())
		return resp
	}
	if empty := get(query); empty.Sequence == nil || *empty.Sequence != 0 || empty.Rows == nil || len(empty.Rows) != 0 {
		t.Fatalf("untouched table = %+v", empty)
	}
	exec(`INSERT INTO scripts VALUES (7), (8), (9007199254740993);
		DELETE FROM scripts WHERE id > 8`)
	first := get(query)
	if first.Sequence == nil || *first.Sequence != 9007199254740993 || first.Next != 7 || !first.More {
		t.Fatalf("first page = %+v", first)
	}
	if second := get(query + "&after=7"); second.Sequence != nil || second.Next != 8 || second.More {
		t.Fatalf("second page = %+v", second)
	}

	a = New(Config{Tokens: reg, Handover: NewStoreHandover(db, nil), Log: quiet()})
	rr := call(a, "GET", path+query+"&after=7", tok, "")
	if rr.Code != http.StatusConflict || errCode(t, rr) != modproto.CodeHandoverRestarted {
		t.Fatalf("continuation after restart = %d %s", rr.Code, rr.Body)
	}
	exec(`INSERT INTO scripts DEFAULT VALUES; DELETE FROM scripts`)
	if replay := get(query); replay.Sequence == nil || *replay.Sequence != 9007199254740994 || replay.Next != 0 || len(replay.Rows) != 0 {
		t.Fatalf("replayed empty table = %+v", replay)
	}

	exec(`UPDATE sqlite_sequence SET seq = '123'`)
	if rr := call(a, "GET", path+query, tok, ""); rr.Code != http.StatusInternalServerError {
		t.Fatalf("malformed sequence = %d %s", rr.Code, rr.Body)
	}
	for _, q := range []string{"", "?include_sequence=0"} {
		if resp := get(q); resp.Sequence != nil || resp.Done {
			t.Errorf("GET %s = %+v", q, resp)
		}
	}
	exec(`INSERT INTO module_handover VALUES ('scripts')`)
	if done := get(query); !done.Done || done.Sequence != nil || done.Next != 0 {
		t.Fatalf("done = %+v", done)
	}
}
