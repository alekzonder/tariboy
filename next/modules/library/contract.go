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
		register(&api, "prompt.show", s.showPrompt),
		register(&api, "prompt.create", s.createPrompt),
		register(&api, "prompt.edit", s.editPrompt),
		register(&api, "prompt.copy", s.copyPrompt),
		register(&api, "prompt.delete", s.deletePrompt),
		register(&api, "catalog.list", s.List),
		register(&api, "catalog.save", s.Save),
		register(&api, "catalog.copy", s.Copy),
		register(&api, "catalog.inspect", s.Inspect),
		register(&api, "catalog.commit", s.Commit),
		register(&api, "catalog.push", s.Push),
		register(&api, "catalog.prepare", s.prepare),
		register(&api, "source.add", s.AddSource),
		register(&api, "source.refresh", s.Refresh),
		register(&api, "source.remove", s.RemoveSource),
		register(&api, "image.from-thread", s.draft),
		register(&api, "image.build", s.build),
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
				return nil, err
			}
			return out, nil
		}); err != nil {
			return moduleproto.Contract{}, err
		}
	}
	return moduleproto.NewContract(manifest, "1.2.0", api.Methods())
}

// Encode safe errors before the inner RPC dispatch masks ordinary Go errors.
func register[P, R any](api *rpckit.Registry, method string, fn func(context.Context, P) (R, error)) error {
	return rpckit.Register(api, method, func(ctx context.Context, in P) (R, error) {
		result, err := fn(ctx, in)
		if err == nil {
			return result, nil
		}
		message := publicMessage(err)
		data, _ := json.Marshal(map[string]any{"error": map[string]string{"code": "library.rejected", "message": message, "level": "error"}})
		return result, &rpckit.Error{Code: -32010, Message: message, Data: data}
	})
}
func publicMessage(err error) string {
	switch err.Error() {
	case "prompt unavailable or revision changed", "only local prompts can be changed", "invalid prompt or too large for RPC", "local prompt already exists", "source registry unavailable", "unknown Source", "unsupported source options", "invalid registry reference", "invalid Git address or branch", "invalid archive URL",
		"choose an existing directory under TARIBOY_BASE_DIR/modules/library/data/sources with the requested access", "choose an existing absolute directory without symlinks or Git metadata with the requested access", "unknown source type", "cannot register Source", "directory unavailable", "confirm source removal",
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
		"copy this external resource to My Library before attaching it", "copy this external image source to My Library before building it",
		"resource unavailable or revision changed", "resource not selected", "image draft exceeds limits":
		return err.Error()
	}
	return "Library request failed. Check source access and the selected revision."
}
