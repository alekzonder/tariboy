package modkit

import (
	"encoding/json"
	"testing"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestScheduledMailReceipt(t *testing.T) {
	for _, raw := range []string{`{}`, `{"completed":false}`, `{"completed":true,"completed":false}`, `{"completed":true,"extra":false}`} {
		if json.Unmarshal([]byte(raw), new(modproto.ScheduledMailResult)) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestAutomaticIterationResult(t *testing.T) {
	for _, raw := range []string{`{}`, `{"state":"done"}`, `{"state":"started","state":"missed"}`} {
		if json.Unmarshal([]byte(raw), new(modproto.AutomaticIterationResult)) == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
