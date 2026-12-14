package storeproto

import (
	"encoding/json"
	"testing"
)

func TestRegistrationJSON(t *testing.T) {
	t.Parallel()
	local := Registration{Name: "team", Source: "/src", Path: "/src"}
	got, err := json.Marshal(local)
	const want = `{"name":"team","source":"/src","path":"/src","ref":"","commit":""}`
	if err != nil || string(got) != want {
		t.Errorf("local registration = %s, %v, want %s", got, err, want)
	}
}
