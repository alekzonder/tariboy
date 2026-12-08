package moduleapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/alekzonder/tariboy/internal/modproto"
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
