package moduleapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// fakeFocus records the calls of the route and answers fixed results.
type fakeFocus struct {
	sets   [][5]string
	clears []modproto.IterationFocusParts
	agents []string
}

func (f *fakeFocus) SetIterationFocus(agent, iteration, key, taskID, epicID string) (int, modproto.IterationFocusParts) {
	f.sets = append(f.sets, [5]string{agent, iteration, key, taskID, epicID})
	return 1, modproto.IterationFocusParts{Labels: true}
}

func (f *fakeFocus) ClearIterationFocus(agent, iteration string, parts modproto.IterationFocusParts) modproto.IterationFocusParts {
	f.clears = append(f.clears, parts)
	f.agents = append(f.agents, agent+"/"+iteration)
	return modproto.IterationFocusParts{Key: true}
}

func focusResult(t *testing.T, body []byte) modproto.IterationFocusResponse {
	t.Helper()
	var env struct {
		Result modproto.IterationFocusResponse `json:"result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	return env.Result
}

func TestIterationFocusRoute(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	focus := &fakeFocus{}
	a := New(Config{Tokens: reg, Focus: focus, Log: quiet()})
	tok, _ := reg.Mint(module(modproto.PermIterationFocus))
	denied, _ := reg.Mint(module(modproto.PermAgentsRead))
	const path = "/api/module/v1/iterations/focus"

	rr := call(a, "POST", path, tok, `{"agent":"alice","iteration":"alice-1","key":"DEV-2","labels":{"task_id":"DEV-2","epic_id":"DEV-1"}}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rr.Code, rr.Body)
	}
	if got := focusResult(t, rr.Body.Bytes()); got != (modproto.IterationFocusResponse{Leases: 1, Set: modproto.IterationFocusParts{Labels: true}}) {
		t.Fatalf("set answer = %+v", got)
	}
	if len(focus.sets) != 1 || focus.sets[0] != [5]string{"alice", "alice-1", "DEV-2", "DEV-2", "DEV-1"} {
		t.Fatalf("sets = %v", focus.sets)
	}

	rr = call(a, "POST", path, tok, `{"agent":"alice","iteration":"alice-1","clear":{"key":true,"labels":false}}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", rr.Code, rr.Body)
	}
	if got := focusResult(t, rr.Body.Bytes()); got != (modproto.IterationFocusResponse{Set: modproto.IterationFocusParts{Key: true}}) {
		t.Fatalf("clear answer = %+v", got)
	}
	if len(focus.clears) != 1 || focus.clears[0] != (modproto.IterationFocusParts{Key: true}) || focus.agents[0] != "alice/alice-1" {
		t.Fatalf("clears = %v %v", focus.clears, focus.agents)
	}

	cases := []struct {
		name, token, body string
		status            int
		code              string
	}{
		{"no permission", denied, `{"agent":"alice","iteration":"alice-1","labels":{"task_id":"DEV-2"}}`, 403, "forbidden"},
		{"no agent", tok, `{"iteration":"alice-1","labels":{"task_id":"DEV-2"}}`, 400, "bad_request"},
		{"no iteration", tok, `{"agent":"alice","labels":{"task_id":"DEV-2"}}`, 400, "bad_request"},
		{"set without task", tok, `{"agent":"alice","iteration":"alice-1","key":"DEV-2"}`, 400, "bad_request"},
		{"bad json", tok, `{`, 400, "bad_json"},
	}
	for _, c := range cases {
		if rr := call(a, "POST", path, c.token, c.body); rr.Code != c.status || errCode(t, rr) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rr.Code, rr.Body, c.status, c.code)
		}
	}
	if len(focus.sets) != 1 || len(focus.clears) != 1 {
		t.Fatalf("a refused call reached the manager: %v %v", focus.sets, focus.clears)
	}

	none := New(Config{Tokens: reg, Log: quiet()})
	if rr := call(none, "POST", path, tok, `{"agent":"alice","iteration":"alice-1","labels":{"task_id":"DEV-2"}}`); rr.Code != 503 || errCode(t, rr) != "unavailable" {
		t.Fatalf("without Focus: %d %s", rr.Code, rr.Body)
	}
}
