package moduleproto

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestCommandContract(t *testing.T) {
	spec := `"command":{"path":"sample.count","summary":"Count words","model":"operation"},"operation":{"stages":{"scan":"Scanning words"},"result":{"count":"integer"}}`
	document := strings.Replace(sample, `"method":"text.count"`, `"method":"text.count",`+spec, 1)
	available := Permissions{Methods: []string{"other.text.count"}, Subscriptions: []string{"core.agent.created"}}
	m, err := Decode(strings.NewReader(document), available)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{"sample.count", "fake.count"}, {"operation", "local"}, {"operation", "request"}, {"Scanning words", `bad\u001b[0m`}, {"integer", "string"}, {`"count":"integer"`, `"token":"integer"`}, {`"count":"integer"`, `"sk-abcdefghijklm":"integer"`}} {
		if _, err := Decode(strings.NewReader(strings.Replace(document, pair[0], pair[1], 1)), available); err == nil {
			t.Errorf("accepted %q", pair)
		}
	}
	alias := m.Commands[0]
	command := *alias.Command
	alias.Name, command.Path, alias.Command = "alias", "sample.alias", &command
	m.Commands = append(m.Commands, alias)
	if err := m.Validate(available); err == nil {
		t.Error("accepted duplicate operation method")
	}
	command.Model, m.Commands[1].Operation = "request", nil
	if err := m.Validate(available); err != nil {
		t.Fatal(err)
	}
	o := m.Commands[0].Operation
	for _, bad := range []string{`{"count":1,"private":"unsafe"}`, `{"count":1,"count":2}`, `{"count":null}`, `{"count":"a"}`, `{"count":1.5}`, `{}`, `[]`} {
		if _, err := o.PublicResult(json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	var r rpckit.Registry
	if err := rpckit.Register(&r, "text.count", func(ctx context.Context, p struct{}) (map[string]int, error) {
		return map[string]int{"count": int(OperationID(ctx))}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterOperations(&r); err != nil {
		t.Fatal(err)
	}
	var result json.RawMessage
	if err := r.Call(t.Context(), OperationMethod, OperationCall{ID: 42, Method: "text.count", Params: json.RawMessage("{}")}, &result); err != nil {
		t.Fatal(err)
	}
	if out, err := o.PublicResult(result); err != nil || string(out) != `{"count":42}` {
		t.Fatal(string(out), err)
	}
	if err := r.Call(t.Context(), "text.count", struct{}{}, &result); err != nil || string(result) != `{"count":0}` {
		t.Fatal(string(result), err)
	}
}

func TestReportRequiresPeerOnlyForOperations(t *testing.T) {
	if err := Report(t.Context(), "scan", 1, 2); err != nil {
		t.Fatal(err)
	}
	if err := Report(context.WithValue(t.Context(), operationKey{}, int64(42)), "scan", 1, 2); err == nil {
		t.Fatal("lost progress without a peer")
	}
}

func TestNestedCommands(t *testing.T) {
	available := Permissions{Methods: []string{"other.text.count"}, Subscriptions: []string{"core.agent.created"}}
	m, err := Decode(strings.NewReader(sample), available)
	if err != nil {
		t.Fatal(err)
	}
	m.Commands[0].Name = "source.add"
	if err := m.Validate(available); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"source", "source.add.next", "source..edit", "source.-edit", ".add", "add."} {
		n := m
		n.Commands = append([]Binding{m.Commands[0]}, Binding{Name: bad, Method: m.Commands[0].Method})
		if n.Validate(available) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	m.Tools[0].Name = "source.add"
	if m.Validate(available) == nil {
		t.Fatal("nested tool")
	}
}

func TestOperationDigest(t *testing.T) {
	schema := OperationSchema{Result: map[string]string{"digest": "sha256"}}
	if err := schema.validate(); err != nil {
		t.Fatal(err)
	}
	valid := strings.Repeat("ab", 32)
	for _, v := range []string{valid, valid + "0", valid[:63], strings.ToUpper(valid), strings.Repeat("z", 64), "secret", ""} {
		raw, _ := json.Marshal(map[string]string{"digest": v})
		if _, err := schema.PublicResult(raw); (err == nil) != (v == valid) {
			t.Fatal(v, err)
		}
	}
}
