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

func TestModuleContractSchemaShapes(t *testing.T) {
	m := Manifest{Name: "sample", Services: []Service{{Name: "items", Methods: []string{"list"}}}}
	verify := func(params, result string) error {
		_, err := NewContract(m, "1.0.0", []rpckit.Method{{Name: "items.list", Params: json.RawMessage(params), Result: json.RawMessage(result)}})
		return err
	}
	const object = `{"type":"object"}`
	const recursive = `{"$defs":{"Node":{"type":"object","properties":{"next":{"$ref":"#/$defs/Node"},"tags":{"type":"array","items":{"type":"string"}},"by_id":{"type":"object","additionalProperties":{"$ref":"#/$defs/Node"}}},"required":["tags"]}},"$ref":"#/$defs/Node"}`
	if err := verify(recursive, recursive); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"type":"nonsense"}`,
		`{"type":"object","properties":[]}`,
		`{"type":"object","properties":{"key":null}}`,
		`{"type":"object","properties":{"key":{"typo":"string"}}}`,
		`{"type":"object","properties":{"key":{"type":"string"}},"required":["key","key"]}`,
		`{"type":"object","required":"key"}`,
		`{"type":"object","required":["missing"]}`,
		`{"type":"object","required":[{}]}`,
		`{"type":"object","additionalProperties":{"type":"array"}}`,
		`{"type":"array"}`,
		`{"type":"array","items":{"type":"nonsense"}}`,
		`{"type":"array","items":{"type":"object","propeties":{}}}`,
		`{"type":"string","enum":"invalid"}`,
		`{"type":"string","enum":["a","a"]}`,
		`{"type":"string","default":{"$ref":"file:///private"}}`,
		`{"type":"object","properties":{"$id":{"type":"number"}}}`,
		`{"type":"object","properties":{"prefixItems":{"type":"number"}}}`,
		`{"type":"array","items":{"type":"number"},"uniqueItems":"yes"}`,
		`{"type":"string","items":{"type":"integer"}}`,
		`{"type":"object","$defs":{"Invalid":{"type":"nonsense"}}}`,
		`{"$defs":{"Alias":{"$ref":"#/$defs/Alias"}},"$ref":"#/$defs/Alias"}`,
	} {
		if err := verify(object, bad); err == nil {
			t.Errorf("accepted result %s", bad)
		}
		if err := verify(bad, object); err == nil {
			t.Errorf("accepted params %s", bad)
		}
	}
}

func TestProviderWatchContract(t *testing.T) {
	m := Manifest{Name: "sample", Events: []string{"updated"}, Services: []Service{{Name: "items", Methods: []string{"list"}}}}
	for _, events := range []string{`[]`, `[""]`, `["sample.unknown"]`, `["other.updated"]`, `["sample.updated","sample.updated"]`, `["sample.updated"]`} {
		raw := `{"version":"1.0.0","methods":[{"name":"sample.items.list","params":{"type":"object"},"result":{},"watch":{"events":` + events + `}}]}`
		if _, err := DecodeContract(m, []byte(raw)); err == nil {
			t.Errorf("watch accepted without publication permission: %s", events)
		}
		granted := m
		granted.Permissions.Methods = []string{"core.event.publish"}
		if _, err := DecodeContract(granted, []byte(raw)); (err == nil) != (events == `["sample.updated"]`) {
			t.Errorf("%s: %v", events, err)
		}
	}
}

func TestProviderStreamContract(t *testing.T) {
	m := Manifest{Name: "sample", Services: []Service{{Name: "log", Methods: []string{"read"}}}}
	raw := `{"version":"1.0.0","methods":[{"name":"sample.log.read","params":{"type":"object"},"result":{},"stream":{"mode":"live","eventSchema":{"type":"string"}}}]}`
	if _, err := DecodeContract(m, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(raw, "live", "other", 1), strings.Replace(raw, `"type":"string"`, `"$ref":"file:///x"`, 1)} {
		if _, err := DecodeContract(m, []byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
