package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/next/libs/moduleproto"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

// Reflect the public signatures separately from the authenticated invocation.
func (s *server) register(reg *rpckit.Registry) (moduleproto.Contract, error) {
	var api rpckit.Registry
	if err := errors.Join(
		rpckit.Register(&api, "catalog.list", s.List),
		rpckit.Register(&api, "catalog.save", s.Save),
		rpckit.Register(&api, "catalog.copy", s.Copy),
		rpckit.Register(&api, "catalog.inspect", s.Inspect),
		rpckit.Register(&api, "catalog.commit", s.Commit),
		rpckit.Register(&api, "catalog.push", s.Push),
		rpckit.Register(&api, "catalog.prepare", s.prepare),
		rpckit.Register(&api, "source.add", s.AddSource),
		rpckit.Register(&api, "source.refresh", s.Refresh),
		rpckit.Register(&api, "source.remove", s.RemoveSource),
		rpckit.Register(&api, "image.from-thread", s.draft),
		rpckit.Register(&api, "image.build", s.build),
	); err != nil {
		return moduleproto.Contract{}, err
	}
	for _, binding := range manifest.Commands {
		if err := rpckit.Register(reg, binding.Method, func(ctx context.Context, in moduleproto.Invocation) (json.RawMessage, error) {
			if in.Caller.Kind != "operator" || in.Caller.Name != "local" {
				return nil, &rpckit.Error{Code: -32003, Message: "operator required"}
			}
			if _, err := binding.Command.ValidateParams(in.Params); err != nil {
				return nil, &rpckit.Error{Code: -32602, Message: "invalid command parameters"}
			}
			var out json.RawMessage
			if err := api.Call(ctx, binding.Method, in.Params, &out); err != nil {
				return nil, &rpckit.Error{Code: -32010, Message: publicMessage(err)}
			}
			return out, nil
		}); err != nil {
			return moduleproto.Contract{}, err
		}
	}
	return moduleproto.NewContract(manifest, "1.0.0", api.Methods())
}

func publicMessage(err error) string {
	switch err.Error() {
	case "source registry unavailable", "unknown Source", "unsupported source options", "invalid registry reference", "invalid Git address or branch", "invalid archive URL",
		"choose an existing directory under TARIBOY_BASE_DIR/modules/library/data/sources with the requested access", "unknown source type", "cannot register Source", "directory unavailable", "confirm source removal",
		"cannot access My Library", "absolute working directory required", "resource contains unsafe paths", "resource details exceed response limit", "draft needs files",
		"editing requires an expected revision", "new skills directory would hide existing resources", "edit only SKILL.md at a checkout root", "cannot record copy origin",
		"invalid file", "invalid draft path", "invalid binary file", "select files and enter a public commit message", "cannot compare checkout",
		"read-only source", "directory is not writable", "source is not writable", "source unavailable", "checkout changed or unavailable",
		"invalid or private source details", "source name already registered", "cannot download Source", "cannot verify Git branch and push access",
		"cannot refresh Source, check access, local edits and unpublished commits", "cannot remove Source, check local edits and unpublished commits",
		"checkout revision changed", "writable Git Source and current HEAD required", "confirm the pending commit and current remote branch",
		"select only reviewed changed files", "cannot commit, check HEAD, staged files and Git identity", "push refused, check access and remote history, local commit retained",
		"pushed but could not save remote revision", "invalid or private role details", "invalid resource kind or name", "invalid, private or unwritable resource files",
		"invalid resource metadata or missing MCP executable", "copy destination already exists", "destination changed or already exists",
		"resource unavailable or revision changed", "resource not selected", "image draft exceeds limits":
		return err.Error()
	}
	return "Library request failed. Check source access and the selected revision."
}
