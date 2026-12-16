package moduleapi

import (
	"encoding/json"
	"net/http"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestEventsRouteBlankTypesMeansDeclaredTypes(t *testing.T) {
	t.Parallel()
	a, tok, st := eventsAPI(t, []string{modproto.EventAgentRemoved})
	addEvent(t, st, modproto.EventAgentRemoved, "a")
	rr := call(a, "GET", "/api/module/v1/events?types=,", tok, "")
	if rr.Code != http.StatusOK || len(decodeEvents(t, rr.Body.Bytes())) != 1 {
		t.Fatalf("status = %d %s, want the declared events", rr.Code, rr.Body)
	}
}

// A module with events.read and no declared event type reads an empty page,
// whatever the log holds; it never reads every type.
func TestEventsRouteNoDeclaredTypesReadsNothing(t *testing.T) {
	t.Parallel()
	for _, declared := range [][]string{nil, {}} {
		a, tok, st := eventsAPI(t, declared)
		addEvent(t, st, modproto.EventAgentRemoved, "a")
		addEvent(t, st, modproto.EventAgentCreated, "b")
		for _, q := range []string{"", "?types=", "?types=,", "?after=0&wait_s=0"} {
			rr := call(a, "GET", "/api/module/v1/events"+q, tok, "")
			if rr.Code != http.StatusOK || len(decodeEvents(t, rr.Body.Bytes())) != 0 {
				t.Fatalf("declared %v, query %q: %d %s, want an empty page", declared, q, rr.Code, rr.Body)
			}
		}
	}
}

func TestOpenAPIDocumentsEventsQuery(t *testing.T) {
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
	for _, p := range doc.Paths["/api/module/v1/events"]["get"].Parameters {
		if p.In == "query" {
			got[p.Name] = true
		}
	}
	for _, n := range []string{"after", "types", "limit", "wait_s"} {
		if !got[n] {
			t.Errorf("query parameter %s is not documented", n)
		}
	}
}
