package protocol

import (
	"strings"
	"testing"
)

func TestDecodeUIResult(t *testing.T) {
	t.Parallel()
	result, err := DecodeUIResult([]byte(`{"message":"Done","items":[{"label":"Count","value":"1"}]}`))
	if err != nil || result.Message != "Done" || len(result.Items) != 1 || result.Items[0].Value != "1" {
		t.Fatalf("%+v %v", result, err)
	}
	for _, raw := range []string{`{}`, `{"message":"ok","url":""}`, `{"message":"ok","items":[{"label":"missing"}]}`, `{"message":"ok","items":null}`, `{"message":"a","message":"b"}`, `{"message":"` + strings.Repeat("x", 4097) + `"}`} {
		if _, err := DecodeUIResult([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
