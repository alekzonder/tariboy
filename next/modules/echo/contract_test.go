package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestModuleContracts(t *testing.T) {
	var reg rpckit.Registry
	c, err := registerServices(&reg)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Methods) != 2 || c.Methods[1].Name != "echo.messages.ping" || !strings.Contains(string(c.Methods[1].Result), `"type":"string"`) {
		t.Fatal(c)
	}
	if err := c.Register(&reg); err != nil {
		t.Fatal(err)
	}
	var live json.RawMessage
	if err := reg.Call(t.Context(), "openrpc", nil, &live); err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(c)
	if err != nil || string(expected) != string(live) {
		t.Fatal("different offline contract", err)
	}
	var reply string
	if err := reg.Call(t.Context(), "messages.ping", nil, &reply); err != nil || reply != "pong" {
		t.Fatal(reply, err)
	}
}
