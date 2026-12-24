package contract

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestContracts(t *testing.T) {
	input := json.RawMessage(`{"$defs":{"P":{"type":"object","properties":{"a":{"type":"integer"},"b":{"type":"boolean"}},"required":["b"]}},"$ref":"#/$defs/P"}`)
	result := json.RawMessage(`{"$defs":{"Node":{"type":"object","properties":{"child":{"$ref":"#/$defs/Node"}}}},"$ref":"#/$defs/Node"}`)
	doc, err := Build("sample", map[string]Source{"sample": {Version: "1.0.0", Methods: []rpckit.Method{{Name: "sample.data.get", Params: input, Result: result}}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(doc)
	if strings.Contains(string(raw), "$defs") || len(doc.Methods) != 1 || doc.Methods[0].Params[0].Name != "b" || !doc.Methods[0].Params[0].Required {
		t.Fatal(string(raw))
	}
}
