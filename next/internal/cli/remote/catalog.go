package remote

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/config"
	ck "github.com/alekzonder/tariboy/next/libs/commandkit"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
	"github.com/alekzonder/tariboy/next/sdk/go/core"
)

//go:generate go test ./generate -run ^TestCatalog$ -update-catalog
//go:embed catalog.json
var catalog []byte

type Binding struct {
	dynamic    bool
	Method     string     `json:"method"`
	Definition ck.Command `json:"definition"`
	Raw        bool       `json:"raw,omitempty"`
}

type Catalog map[string]Binding

func Builtins(data []byte) Catalog {
	if data == nil {
		data = catalog
	}
	var commands Catalog
	if err := json.Unmarshal(data, &commands); err != nil {
		panic(err)
	}
	type rpcArgs struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	add := func(path, summary, example string, opts ...ck.Option) {
		c, err := ck.Define[rpcArgs](path, append(opts, ck.Summary(summary), ck.Description("Use tariboy rpc methods to discover available methods."), ck.Examples("tariboy rpc "+example))...)
		if err != nil {
			panic(err)
		}
		commands[strings.ReplaceAll(path, ".", " ")] = Binding{Definition: c}
	}
	method := ck.Arg("method").Required().Help("Fully qualified RPC method")
	params := ck.Arg("params").Help("JSON parameters").Default(json.RawMessage("{}"))
	add("rpc.methods", "List live RPC methods", "methods")
	add("rpc.describe", "Show RPC schemas", "describe core.agent.list", method)
	add("rpc.call", "Call an RPC method", "call core.agent.list '{}'", method, params, ck.Watchable())
	add("rpc.watch", "Watch an RPC read", "watch core.agent.list '{}'", method, params, ck.Stream())
	return commands
}

func (c Catalog) Paths() []string { return slices.Sorted(maps.Keys(c)) }

type discovery struct {
	Commands []struct {
		Path       []string
		Method     string
		Definition *ck.Command
	}
	Methods []rpckit.Method
}

func Discover(ctx context.Context, c config.Config, group string) (Catalog, error) {
	cl, err := Client(c)
	if err != nil {
		return nil, err
	}
	defer cl.Client.CloseIdleConnections()
	var d discovery
	if err := observeCommand(ctx, c, cl).Call(ctx, "daemon.discover", struct{}{}, &d); err != nil {
		return nil, err
	}
	return d.commands(group)
}

func DiscoverSDK(ctx context.Context, c config.Config, group string) (Catalog, error) {
	conn, err := Connection(ctx, c)
	if err != nil {
		return nil, err
	}
	d, err := discoverSDK(ctx, core.NewClient(conn))
	if err != nil {
		return nil, err
	}
	return d.commands(group)
}

func discoverSDK(ctx context.Context, c *core.Client) (discovery, error) {
	result, err := c.Daemon.Discover(ctx, core.DaemonDiscoverParams{})
	if err != nil {
		return discovery{}, err
	}
	var d discovery
	err = convert(result, &d)
	return d, err
}

func (d discovery) commands(group string) (Catalog, error) {
	result := Catalog{}
	seen := map[string]bool{}
	flags := config.Flags()
	for _, cmd := range d.Commands {
		if len(cmd.Path) < 2 || cmd.Path[0] != group {
			continue
		}
		key := strings.Join(cmd.Path, " ")
		if seen[key] {
			delete(result, key)
			continue
		}
		seen[key] = true
		if !strings.HasPrefix(cmd.Method, group+".") || strings.Count(cmd.Method, ".") != 2 || !slices.ContainsFunc(d.Methods, func(m rpckit.Method) bool { return m.Name == cmd.Method }) {
			return nil, errors.New("invalid or conflicting module binding")
		}
		path := strings.Join(cmd.Path, ".")
		def := cmd.Definition
		if def == nil {
			def = &ck.Command{Path: path, Summary: "Call a module command", Model: "request", Fields: []ck.Field{{Key: "params", Name: "params", Positional: true, Type: "json", Default: json.RawMessage("{}")}}}
		}
		if def.Validate() != nil || def.Path != path || strings.Count(path, ".") != len(cmd.Path)-1 || def.Watchable || (def.Model != "request" && def.Model != "operation") {
			return nil, errors.New("invalid module command")
		}
		if slices.ContainsFunc(def.Fields, func(f ck.Field) bool {
			return flags.Lookup(f.Name) != nil || f.Name == "context" || f.Name == "version"
		}) {
			continue
		}
		result[key] = Binding{dynamic: true, Method: cmd.Method, Definition: *def, Raw: cmd.Definition == nil}
	}
	return result, nil
}
