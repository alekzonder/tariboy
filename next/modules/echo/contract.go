package main

import (
	"context"
	_ "embed"
	"encoding/json"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

//go:embed module.json
var manifestJSON []byte

func registerServices(reg *rpckit.Registry) (moduleproto.Contract, error) {
	var m moduleproto.Manifest
	if err := json.Unmarshal(manifestJSON, &m); err != nil {
		return moduleproto.Contract{}, err
	}
	if err := rpckit.Register(reg, "messages.ping", func(context.Context, struct{}) (string, error) { return "pong", nil }); err != nil {
		return moduleproto.Contract{}, err
	}
	if err := rpckit.Register(reg, "messages.count", count); err != nil {
		return moduleproto.Contract{}, err
	}
	return moduleproto.NewContract(m, "1.0.0", reg.Methods())
}
