package main

import (
	"testing"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func TestLibraryContract(t *testing.T) {
	var reg rpckit.Registry
	s := newServer(t.TempDir())
	contract, err := s.register(&reg)
	if err != nil || len(contract.Methods) < 10 {
		t.Fatal(err)
	}
	for _, c := range manifest.Commands {
		if err := reg.Call(t.Context(), c.Method, moduleproto.Invocation{Caller: moduleproto.Caller{Kind: "module", Name: "other"}, Params: []byte("{}")}, nil); err == nil {
			t.Fatal(c.Method)
		}
	}
	var out struct{ Sources []struct{ ID string } }
	if err := reg.Call(t.Context(), "catalog.list", moduleproto.Invocation{Caller: moduleproto.Caller{Kind: "operator", Name: "local"}, Params: []byte("{}")}, &out); err != nil || len(out.Sources) == 0 || out.Sources[0].ID != "my" {
		t.Fatal(out, err)
	}
}
