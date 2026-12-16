package moduleapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const guardPath = "/api/module/v1/handover/script_result_outbox"

// guardStore returns a daemon database with two rows in script_result_outbox
// and a token of the scripts module that may read the table.
func guardStore(t *testing.T) (*store.Store, *modulehost.TokenRegistry, string) {
	t.Helper()
	st := storetest.Open(t)
	for _, k := range []string{"z", "a"} {
		if _, err := st.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, next_attempt_at)
			VALUES (?, 's', ?, 'alice', 'p', '2026-12-08T00:00:00Z')`, k, "r"+k); err != nil {
			t.Fatal(err)
		}
	}
	reg := modulehost.NewTokenRegistry(nil)
	id := module()
	id.LegacyTables = []string{"script_result_outbox"}
	tok, _ := reg.Mint(id)
	return st, reg, tok
}

// page reads one row of script_result_outbox after the cursor after.
func page(t *testing.T, a *API, tok string, after int64) (int, modproto.HandoverResponse) {
	t.Helper()
	rr := call(a, "GET", guardPath+"?limit=1&after="+strconv.FormatInt(after, 10), tok, "")
	var resp modproto.HandoverResponse
	if rr.Code == http.StatusOK {
		resp, _ = decodeHandover(t, rr.Body.Bytes())
	}
	return rr.Code, resp
}

// wantRestarted checks a 409 handover_restarted answer and its message.
func wantRestarted(t *testing.T, a *API, tok string, after int64) {
	t.Helper()
	rr := call(a, "GET", guardPath+"?limit=1&after="+strconv.FormatInt(after, 10), tok, "")
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	const msg = "table script_result_outbox changed its row order since the first page; read it again from the first page"
	if rr.Code != http.StatusConflict || body.Error.Code != modproto.CodeHandoverRestarted || body.Error.Message != msg {
		t.Fatalf("after=%d: %d %s, want 409 handover_restarted", after, rr.Code, rr.Body)
	}
}

// A compaction between two pages of one pass refuses the second page; the
// module reads the table again from the first page, and that pass works.
//
// Not parallel: the compaction generation is process-wide, and a compaction
// here would refuse the pages of a parallel test.
func TestHandoverRefusesAPageAfterACompaction(t *testing.T) {
	st, reg, tok := guardStore(t)
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(st.DB, nil), Log: quiet()})

	code, first := page(t, a, tok, 0)
	if code != http.StatusOK || len(first.Rows) != 1 || !first.More {
		t.Fatalf("first page = %d %+v", code, first)
	}
	if err := st.Compact(); err != nil {
		t.Fatal(err)
	}
	wantRestarted(t, a, tok, first.Next)
	// Still refused: the pass is not repaired by asking again.
	wantRestarted(t, a, tok, first.Next)

	code, again := page(t, a, tok, 0)
	if code != http.StatusOK || len(again.Rows) != 1 || again.Rows[0]["idempotency_key"] != "z" {
		t.Fatalf("first page again = %d %+v", code, again)
	}
	code, second := page(t, a, tok, again.Next)
	if code != http.StatusOK || len(second.Rows) != 1 || second.Rows[0]["idempotency_key"] != "a" || second.More {
		t.Fatalf("second page of the new pass = %d %+v", code, second)
	}
}

// A page after the first one with no pass recorded, as after a daemon
// restart between two pages, is refused.
func TestHandoverRefusesAPageWithoutAPass(t *testing.T) {
	t.Parallel()
	st, reg, tok := guardStore(t)
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(st.DB, nil), Log: quiet()})
	code, first := page(t, a, tok, 0)
	if code != http.StatusOK {
		t.Fatalf("first page = %d", code)
	}
	restarted := New(Config{Tokens: reg, Handover: NewStoreHandover(st.DB, nil), Log: quiet()})
	wantRestarted(t, restarted, tok, first.Next)
	// The handover that served the first page serves the second.
	if code, second := page(t, a, tok, first.Next); code != http.StatusOK || len(second.Rows) != 1 {
		t.Fatalf("second page = %d %+v", code, second)
	}
}

// A compaction that runs while a page is read refuses that page: the
// generation is read before and after the query.
func TestHandoverRefusesAPageReadDuringACompaction(t *testing.T) {
	t.Parallel()
	st, reg, tok := guardStore(t)
	// The generation is read once for the first page and twice for the
	// second; it moves between the two reads of the second page, as when a
	// compaction starts while the query runs.
	var reads atomic.Int64
	gen := func() (uint64, int) {
		if reads.Add(1) <= 2 {
			return 0, 0
		}
		return 1, 0
	}
	a := New(Config{Tokens: reg, Handover: newStoreHandover(st.DB, nil, gen), Log: quiet()})
	code, first := page(t, a, tok, 0)
	if code != http.StatusOK {
		t.Fatalf("first page = %d", code)
	}
	wantRestarted(t, a, tok, first.Next)
	if n := reads.Load(); n != 3 {
		t.Fatalf("generation reads = %d, want 3", n)
	}
}

// A done table answers done before any pass check.
func TestHandoverDoneTableNeedsNoPass(t *testing.T) {
	t.Parallel()
	st, reg, tok := guardStore(t)
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(st.DB, nil), Log: quiet()})
	if rr := call(a, "POST", guardPath+"/done", tok, ""); rr.Code != http.StatusOK {
		t.Fatalf("done = %d %s", rr.Code, rr.Body)
	}
	rr := call(a, "GET", guardPath+"?after=7", tok, "")
	if resp, _ := decodeHandover(t, rr.Body.Bytes()); rr.Code != http.StatusOK || !resp.Done {
		t.Fatalf("done table = %d %s", rr.Code, rr.Body)
	}
}

// Hold the only writer to keep two compactions between generation changes.
// VACUUM on that connection moves the rows while the generation stays even
// and fixed. Reads through the separate pool can still see the changes.
// Sequential because the grant and the compaction state are process-wide.
func TestHandoverStrictDuringCompaction(t *testing.T) {
	st, reg, id := strictHandoverStore(t)
	tok, err := reg.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`CREATE TABLE handover_values (payload TEXT);
		INSERT INTO handover_values(rowid, payload) VALUES (10, 'first'), (20, 'second')`); err != nil {
		t.Fatal(err)
	}
	a := New(Config{Tokens: reg, Handover: NewStoreHandover(st.Reader(), nil), Log: quiet()})
	const path = strictPath + "?limit=1"
	wantConflict := func(query string) {
		t.Helper()
		rr := call(a, "GET", path+query, tok, "")
		if rr.Code != http.StatusConflict || errCode(t, rr) != modproto.CodeHandoverRestarted {
			t.Errorf("GET %s: %d %s, want 409 handover_restarted", query, rr.Code, rr.Body)
		}
	}
	func() {
		conn, err := st.DB.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		gen := store.CompactionGeneration()
		const attempts = 2
		done := make(chan error, attempts)
		for range attempts {
			go func() { done <- st.Compact() }()
		}
		defer func() {
			conn.Close()
			for range attempts {
				if err := <-done; err != nil {
					t.Error(err)
				}
			}
		}()
		deadline := time.Now().Add(5 * time.Second)
		for store.CompactionGeneration() != gen+attempts {
			if time.Now().After(deadline) {
				t.Fatal("compactions never started")
			}
			time.Sleep(time.Millisecond)
		}
		wantConflict("")
		if _, err := conn.ExecContext(t.Context(), `VACUUM`); err != nil {
			t.Fatal(err)
		}
		wantConflict("&after=10")
		if got, active := store.CompactionState(); got != gen+attempts || active != attempts {
			t.Fatalf("generation %d, active %d, want %d and %d", got, active, gen+attempts, attempts)
		}
	}()
	wantConflict("&after=10")
	var after int64
	for i, want := range []string{"first", "second"} {
		rr := call(a, "GET", path+"&after="+strconv.FormatInt(after, 10), tok, "")
		resp, _ := decodeHandover(t, rr.Body.Bytes())
		if rr.Code != http.StatusOK || len(resp.Rows) != 1 || resp.Rows[0]["payload"] != want ||
			resp.Next != int64(i+1) || resp.More != (i == 0) {
			t.Fatalf("page %d after restart = %d %+v", i, rr.Code, resp)
		}
		after = resp.Next
	}
}

// A compaction that begins and ends during either query must discard the
// page. In particular a rejected first page cannot establish a new pass.
func TestHandoverStrictCompactionDuringQuery(t *testing.T) {
	st, reg, id := strictHandoverStore(t)
	tok, err := reg.Mint(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`CREATE TABLE handover_values (payload TEXT);
		INSERT INTO handover_values VALUES ('first'), ('second')`); err != nil {
		t.Fatal(err)
	}
	for _, after := range []int{0, 1} {
		var reads int
		gen := func() (uint64, int) {
			reads++
			if reads >= 2+2*after {
				return 2, 0
			}
			return 0, 0
		}
		a := New(Config{Tokens: reg, Handover: newStoreHandover(st.DB, nil, gen), Log: quiet()})
		const path = strictPath + "?limit=1&include_sequence=1"
		if after > 0 {
			if rr := call(a, "GET", path, tok, ""); rr.Code != http.StatusOK {
				t.Fatalf("first page = %d", rr.Code)
			}
		}
		rr := call(a, "GET", path+"&after="+strconv.Itoa(after), tok, "")
		if rr.Code != http.StatusConflict || errCode(t, rr) != modproto.CodeHandoverRestarted {
			t.Errorf("after=%d: %d %s, want 409 handover_restarted", after, rr.Code, rr.Body)
		}
	}
}
