package moduleapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/plugins"
	"github.com/alekzonder/tariboy/internal/store"
	"github.com/alekzonder/tariboy/internal/store/storetest"
)

const guardPath = "/api/module/v1/handover/script_result_outbox"

// guardStore returns a daemon database with two rows in script_result_outbox
// and a token of the scripts module that may read the table.
func guardStore(t *testing.T) (*store.Store, *plugins.TokenRegistry, string) {
	t.Helper()
	st := storetest.Open(t)
	for _, k := range []string{"z", "a"} {
		if _, err := st.DB.Exec(`INSERT INTO script_result_outbox(idempotency_key, script_id, run_id, agent, payload, next_attempt_at)
			VALUES (?, 's', ?, 'alice', 'p', '2026-12-08T00:00:00Z')`, k, "r"+k); err != nil {
			t.Fatal(err)
		}
	}
	reg := plugins.NewTokenRegistry(nil)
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
	gen := func() uint64 {
		if reads.Add(1) <= 2 {
			return 0
		}
		return 1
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
