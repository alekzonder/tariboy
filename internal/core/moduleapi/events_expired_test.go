package moduleapi

import (
	"encoding/json"
	"net/http"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestEventsExpiredCursorCarriesFirstSeq(t *testing.T) {
	t.Parallel()
	a, tok, st := eventsAPI(t, []string{modproto.EventAgentCreated})
	for range 4 {
		addEvent(t, st, modproto.EventAgentCreated, "a")
	}
	if _, err := st.DB.Exec(`DELETE FROM module_events WHERE seq <= 2`); err != nil {
		t.Fatal(err)
	}
	rr := call(a, "GET", "/api/module/v1/events?after=0", tok, "")
	if rr.Code != http.StatusGone {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				FirstSeq int64 `json:"first_seq"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env.Error.Code != modproto.CodeCursorExpired || env.Error.Details.FirstSeq != 3 {
		t.Fatalf("error = %+v, want cursor_expired with first_seq 3", env.Error)
	}
}

// A cursor greater than the last issued seq is expired too: the daemon
// database went back to an older copy.
func TestEventsCursorAheadOfTheLogIsExpired(t *testing.T) {
	t.Parallel()
	a, tok, st := eventsAPI(t, []string{modproto.EventAgentCreated})
	for range 2 {
		addEvent(t, st, modproto.EventAgentCreated, "a")
	}
	if rr := call(a, "GET", "/api/module/v1/events?after=2", tok, ""); rr.Code != http.StatusOK {
		t.Fatalf("after=2 (the last seq) = %d %s, want 200", rr.Code, rr.Body)
	}
	rr := call(a, "GET", "/api/module/v1/events?after=9", tok, "")
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				FirstSeq int64 `json:"first_seq"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusGone || env.Error.Code != modproto.CodeCursorExpired || env.Error.Details.FirstSeq != 1 {
		t.Fatalf("after=9 = %d %s, want 410 cursor_expired with first_seq 1", rr.Code, rr.Body)
	}
}
