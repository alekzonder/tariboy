package modproto

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestStoreCallbackMessages(t *testing.T) {
	t.Parallel()
	if PermStoresCallbacks != "stores.callbacks" {
		t.Fatalf("unexpected permission %q", PermStoresCallbacks)
	}
	checkStoreMessage(t, AgentImageBuildRequest{Agent: "alice", Name: "demo", Tag: "", Path: "./src"},
		`{"agent":"alice","name":"demo","tag":"","path":"./src"}`)
	checkStoreMessage(t, AgentImageBuildRequest{Agent: "alice", Name: "demo", Tag: "draft", Path: "/src"},
		`{"agent":"alice","name":"demo","tag":"draft","path":"/src"}`)
	checkStoreMessage(t, AgentImageBuildResult{Name: "demo", Tag: "draft", Tags: []string{"draft"}, Digest: "abc", Layers: 2},
		`{"name":"demo","tag":"draft","tags":["draft"],"digest":"abc","layers":2}`)
	checkStoreMessage(t, AgentImageBuildResult{Name: "demo", Tag: "1.2.3", Tags: []string{"1.2.3", "latest"}, Digest: "abc", Layers: 0},
		`{"name":"demo","tag":"1.2.3","tags":["1.2.3","latest"],"digest":"abc","layers":0}`)
	checkStoreMessage(t, AutoImageBuildRequest{Selector: "store/demo"}, `{"selector":"store/demo"}`)
	checkStoreMessage(t, StoreRemovedRequest{Name: "alias", Source: " /local store "},
		`{"name":"alias","source":" /local store "}`)
	checkStoreMessage(t, StoreCallbackResult{Completed: true}, `{"completed":true}`)
}

func checkStoreMessage[T any](t *testing.T, want T, wire string) {
	t.Helper()
	data, err := json.Marshal(want)
	if err != nil || string(data) != wire {
		t.Fatalf("marshal %T = %s, %v, want %s", want, data, err, wire)
	}
	var got T
	if err := json.Unmarshal(data, &got); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unmarshal %s = %#v, %v, want %#v", data, got, err, want)
	}
	reject := func(raw string) {
		t.Helper()
		if err := json.Unmarshal([]byte(raw), &got); err == nil {
			t.Errorf("%T accepted %s", want, raw)
		}
	}
	reject(`{"extra":true,` + wire[1:])
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		field := `"` + key + `":` + string(value)
		reject("{" + field + "," + wire[1:])
		partial := maps.Clone(fields)
		delete(partial, key)
		missing, err := json.Marshal(partial)
		if err != nil {
			t.Fatal(err)
		}
		reject(string(missing))
		for _, invalid := range []string{"null", "{}", `"\ud800"`} {
			reject(strings.Replace(wire, field, `"`+key+`":`+invalid, 1))
		}
	}
}

func TestStoreCallbackInvalidValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		out  any
		wire string
	}{
		{&AgentImageBuildRequest{}, `{"agent":"","name":"demo","tag":"","path":"."}`},
		{&AutoImageBuildRequest{}, `{"selector":" "}`},
		{&StoreRemovedRequest{}, `{"name":"","source":"src"}`},
		{&StoreRemovedRequest{}, `{"name":"alias","source":" "}`},
		{&AgentImageBuildResult{}, `{"name":"","tag":"v","tags":["v"],"digest":"abc","layers":1}`},
		{&AgentImageBuildResult{}, `{"name":"demo","tag":"v","tags":["v"],"digest":"","layers":1}`},
		{&AgentImageBuildResult{}, `{"name":"demo","tag":"v","tags":[],"digest":"abc","layers":1}`},
		{&AgentImageBuildResult{}, `{"name":"demo","tag":"v","tags":["latest","v"],"digest":"abc","layers":1}`},
		{&AgentImageBuildResult{}, `{"name":"demo","tag":"v","tags":["v",null],"digest":"abc","layers":1}`},
		{&AgentImageBuildResult{}, `{"name":"demo","tag":"v","tags":["v"," "],"digest":"abc","layers":1}`},
		{&AgentImageBuildResult{}, `{"name":"demo","tag":"v","tags":["v"],"digest":"abc","layers":-1}`},
		{&StoreCallbackResult{}, `{"completed":false}`},
	} {
		if err := json.Unmarshal([]byte(tc.wire), tc.out); err == nil {
			t.Errorf("%T accepted %s", tc.out, tc.wire)
		}
	}
}
