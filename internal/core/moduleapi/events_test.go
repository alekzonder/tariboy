package moduleapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modevents"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/store"
	"github.com/alekzonder/tariboy/internal/core/store/storetest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func eventsAPI(t *testing.T, declared []string) (*API, string, *store.Store) {
	t.Helper()
	st := storetest.Open(t)
	reg := modulehost.NewTokenRegistry(nil)
	id := module(modproto.PermEventsRead)
	id.Events = declared
	tok, _ := reg.Mint(id)
	return New(Config{Tokens: reg, Events: modevents.New(st), Log: quiet()}), tok, st
}

func addEvent(t *testing.T, st *store.Store, typ, agent string) {
	t.Helper()
	if _, err := st.DB.Exec(`INSERT INTO module_events(type,agent,ts) VALUES (?,?,'2026-12-08T00:00:00Z')`, typ, agent); err != nil {
		t.Fatal(err)
	}
}

func decodeEvents(t *testing.T, body []byte) []modproto.Event {
	t.Helper()
	var env struct {
		Result modproto.EventsResponse `json:"result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	return env.Result.Events
}

func TestEventsRouteDefaultsToDeclaredTypes(t *testing.T) {
	t.Parallel()
	a, tok, st := eventsAPI(t, []string{modproto.EventAgentRemoved})
	addEvent(t, st, modproto.EventAgentCreated, "a")
	addEvent(t, st, modproto.EventAgentRemoved, "a")
	rr := call(a, "GET", "/api/module/v1/events", tok, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
	ev := decodeEvents(t, rr.Body.Bytes())
	if len(ev) != 1 || ev[0].Type != modproto.EventAgentRemoved {
		t.Fatalf("events = %+v, want only the declared agent.removed", ev)
	}
	rr = call(a, "GET", "/api/module/v1/events?after="+"1&types=agent.removed&limit=1", tok, "")
	if rr.Code != http.StatusOK || len(decodeEvents(t, rr.Body.Bytes())) != 1 {
		t.Fatalf("filtered = %d %s", rr.Code, rr.Body)
	}
}

func TestEventsRouteUndeclaredTypeIs403(t *testing.T) {
	t.Parallel()
	a, tok, _ := eventsAPI(t, []string{modproto.EventAgentRemoved})
	rr := call(a, "GET", "/api/module/v1/events?types=agent.removed,agent.created", tok, "")
	if rr.Code != http.StatusForbidden || errCode(t, rr) != "forbidden" {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
}

func TestEventsRouteNoDeclaredEventsIsEmpty(t *testing.T) {
	t.Parallel()
	a, tok, st := eventsAPI(t, nil)
	addEvent(t, st, modproto.EventAgentCreated, "a")
	rr := call(a, "GET", "/api/module/v1/events", tok, "")
	if rr.Code != http.StatusOK || len(decodeEvents(t, rr.Body.Bytes())) != 0 {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
}

func TestEventsRouteExpiredCursorIs410(t *testing.T) {
	t.Parallel()
	a, tok, st := eventsAPI(t, []string{modproto.EventAgentCreated})
	addEvent(t, st, modproto.EventAgentCreated, "a")
	addEvent(t, st, modproto.EventAgentCreated, "b")
	if _, err := st.DB.Exec(`DELETE FROM module_events WHERE seq = 1`); err != nil {
		t.Fatal(err)
	}
	rr := call(a, "GET", "/api/module/v1/events?after=0", tok, "")
	if rr.Code != http.StatusGone || errCode(t, rr) != modproto.CodeCursorExpired {
		t.Fatalf("status = %d %s", rr.Code, rr.Body)
	}
}

func TestEventsRouteBadParametersAre400(t *testing.T) {
	t.Parallel()
	a, tok, _ := eventsAPI(t, []string{modproto.EventAgentCreated})
	for _, q := range []string{"after=x", "after=-1", "limit=0", "limit=501", "wait_s=26"} {
		if rr := call(a, "GET", "/api/module/v1/events?"+q, tok, ""); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d %s", q, rr.Code, rr.Body)
		}
	}
}

func TestEventsRouteNeedsPermission(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	tok, _ := reg.Mint(module(modproto.PermAgentsRead))
	a := New(Config{Tokens: reg, Log: quiet()})
	if rr := call(a, "GET", "/api/module/v1/events", tok, ""); rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d", rr.Code)
	}
}
