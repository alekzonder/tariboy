package taskproto

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestQueueWireContract(t *testing.T) {
	t.Parallel()
	if CustomerAgentPoolEnv != "CUSTOMER_AGENT_POOL" {
		t.Errorf("CustomerAgentPoolEnv = %q", CustomerAgentPoolEnv)
	}
	for _, tc := range []struct {
		value any
		want  string
	}{
		{QueueWorkflowTrigger{CreatedAfterSequence: 4, ActivationSequenceSet: true},
			`{"id":0,"queue":"","pattern":"","action":"","enabled":false,"created_by":"","created_at":"","updated_at":""}`},
		{QueueSecretInfo{Key: "TOKEN", UpdatedAt: "now"},
			`{"key":"TOKEN","updated_at":"now"}`},
		{QueueEnvVar{Key: "MODE", Value: "debug", UpdatedAt: "now"},
			`{"key":"MODE","value":"debug","updated_at":"now"}`},
		{Queue{Revision: 7},
			`{"prefix":"","name":"","description":"","owners":null,"responsible_agent":"","revision":7,"created_at":"","updated_at":""}`},
		{AgentPool{Revision: 9},
			`{"id":0,"queue":"","name":"","agents":null,"revision":9,"created_at":"","updated_at":""}`},
		{QueueWorkflow{Revision: 3},
			`{"queue":"","name":"","version":"","digest":"","tag":"","revision":3,"updated_at":""}`},
	} {
		got, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("%T JSON = %s, want %s", tc.value, got, tc.want)
		}
	}

	type settings struct {
		Queue Queue
		Pool  AgentPool
	}
	for _, names := range [][]string{nil, {}} {
		want := settings{Queue{Owners: names}, AgentPool{Agents: names}}
		data, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		var got settings
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("round trip = %#v, want %#v", got, want)
		}
	}
}
