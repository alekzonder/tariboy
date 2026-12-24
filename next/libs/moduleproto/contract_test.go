package moduleproto

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestModuleContracts(t *testing.T) {
	m := Manifest{Name: "sample", Services: []Service{{Name: "messages", Methods: []string{"ping"}}}}
	method := rpckit.Method{Name: "messages.ping", Params: json.RawMessage(`{"type":"object"}`), Result: json.RawMessage(`{"$defs":{"Reply":{"type":"string"}},"$ref":"#/$defs/Reply"}`)}
	contract, err := NewContract(m, "1.0.0", []rpckit.Method{method})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeContract(m, b); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(string(b), "1.0.0", "1.0", -1),
		strings.Replace(string(b), "sample.", "other.", -1),
		strings.Replace(string(b), "sample.messages.ping", "sample.openrpc", -1),
		strings.Replace(string(b), "#/$defs/Reply", "file:///tmp/private", -1),
		strings.Replace(string(b), "#/$defs/Reply", "#/$defs/Missing", -1),
		strings.Replace(string(b), `"version"`, `"servers":[],"version"`, -1),
		strings.Replace(string(b), `"params"`, `"x-tariboy-watch":true,"params"`, -1),
		strings.Replace(string(b), `"params"`, `"params":{},"params"`, -1),
		`{"version":"1.0.0","methods":[]}`,
	} {
		if _, err := DecodeContract(m, []byte(bad)); err == nil {
			t.Error(bad)
		}
	}
	if _, err := NewContract(m, "1.0.0", []rpckit.Method{method, method}); err == nil {
		t.Fatal("duplicate methods")
	}
	method.Result = json.RawMessage(`{"type":"string","description":"` + strings.Repeat("x", rpckit.MaxMessageSize) + `"}`)
	if _, err := NewContract(m, "1.0.0", []rpckit.Method{method}); err == nil {
		t.Fatal("oversized contract")
	}
}
