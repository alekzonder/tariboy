package transport

import (
	"errors"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/api"
	"github.com/alekzonder/tariboy/next/internal/contract"
	"github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/harnesskit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

func (s *Server) registerTransportMethods() error {
	if s.access.Kind != Admin {
		if err := s.access.Settings.register(s.reg); err != nil {
			return err
		}
		if err := api.RegisterIdentity(s.reg); err != nil {
			return err
		}
	}
	return errors.Join(
		api.RegisterOperator(s.reg, "core.thread.watch", nil, s.threadWatch),
		rpckit.DeclareStream[harnesskit.Event](s.reg, "core.thread.watch", "buffered"),
		api.RegisterOperator(s.reg, "daemon.stream", nil, s.subscribeStream),
		api.RegisterOperator(s.reg, "daemon.watch", nil, s.watch),
		api.RegisterOperator(s.reg, "daemon.unwatch", nil, unwatch))
}

type threadEvents struct {
	ID string `json:"id"`
	core.ThreadBatch
}

func (s *Server) coreSource() (contract.Source, error) {
	src := contract.Source{Version: contract.CoreVersion, Commands: map[string]*commandkit.Command{}}
	for _, cmd := range s.commands {
		src.Commands[cmd.Method] = cmd.RPCDefinition()
	}
	for _, m := range s.reg.Methods() {
		if sharedMethod(m.Name) {
			src.Methods = append(src.Methods, m)
		}
	}
	changed, err := rpckit.Schema[change]()
	if err != nil {
		return src, err
	}
	events, err := rpckit.Schema[threadEvents]()
	if err != nil {
		return src, err
	}
	streamed, err := rpckit.Schema[streamMessage]()
	if err != nil {
		return src, err
	}
	src.Methods = append(src.Methods, rpckit.Method{Name: "daemon.streamed", Params: streamed}, rpckit.Method{Name: "daemon.changed", Params: changed}, rpckit.Method{Name: "core.thread.events", Params: events})
	return src, nil
}

// CoreDocument builds the public SDK without opening a runtime or a listener.
func CoreDocument() (contract.Document, error) {
	a, err := api.New(nil, api.Identity{}, nil)
	if err != nil {
		return contract.Document{}, err
	}
	s := Server{reg: a.Registry, commands: a.Commands}
	if err = s.registerTransportMethods(); err != nil {
		return contract.Document{}, err
	}
	src, err := s.coreSource()
	if err != nil {
		return contract.Document{}, err
	}
	return contract.Build("core", map[string]contract.Source{"core": src})
}
