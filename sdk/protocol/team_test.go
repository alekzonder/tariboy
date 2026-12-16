package protocol

import (
	"encoding/json"
	"testing"
)

func TestComposeTeamRequiresCompleteWrites(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		dst any
		raw string
	}{
		{new(TeamCreateGroupRequest), `{"name":"red","name":"blue","lead":""}`},
		{new(TeamRunAgentRequest), `{"name":"lead","image":"bare","group":"red"}`},
	} {
		if err := json.Unmarshal([]byte(tc.raw), tc.dst); err == nil {
			t.Errorf("accepted %s", tc.raw)
		}
	}
}
