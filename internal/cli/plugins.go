package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/modulemanifest"
)

type discoveryCaller interface {
	Caller
	CallContext(context.Context, string, string, any) (json.RawMessage, error)
}

func LoadContributions(ctx context.Context, reg *Registry, call discoveryCaller, stdin io.Reader, reserved ...string) error {
	raw, err := call.CallContext(ctx, "GET", "/api/module-contributions", map[string]string{})
	if err != nil {
		return err
	}
	var response struct {
		CommandSets   []modulemanifest.CommandSet   `json:"command_sets"`
		Contributions []modulemanifest.Contribution `json:"plugins"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return fmt.Errorf("decode module contributions: %w", err)
	}
	return mergeContributions(reg, response.CommandSets, response.Contributions, call, stdin, reserved...)
}

// A provider may contribute both API commands and actions. Stage them together
// so a conflict anywhere rejects its entire contribution.
func mergeContributions(reg *Registry, sets []modulemanifest.CommandSet, actions []modulemanifest.Contribution, call Caller, stdin io.Reader, reserved ...string) error {
	providers := map[string]*Registry{}
	var names []string
	var errs []error
	stage := func(name string, add func(*Registry) error) {
		if slices.Contains(reserved, name) {
			return
		}
		r, ok := providers[name]
		if !ok {
			r = registry.New[*Ctx]()
			providers[name] = r
			names = append(names, name)
		}
		if r != nil {
			if err := add(r); err != nil {
				providers[name] = nil
				errs = append(errs, err)
			}
		}
	}
	for _, set := range sets {
		stage(set.Name, func(r *Registry) error {
			m, err := set.Manifest()
			if err != nil {
				return err
			}
			return RegisterModule(r, m, nil)
		})
	}
	for _, c := range actions {
		if len(c.Commands) == 0 {
			continue
		}
		stage(c.Name, func(r *Registry) error { return stageContribution(r, c, call, stdin) })
	}
	for _, name := range names {
		r := providers[name]
		if r == nil {
			continue
		}
		if err := registerCommands(reg, r.Groups(), r.Commands(), nil); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func stageContribution(reg *Registry, contribution modulemanifest.Contribution, call Caller, stdin io.Reader) error {
	if _, exists := reg.Group(contribution.Name); !exists {
		summary := contribution.Description
		if summary == "" {
			summary = "Manage " + contribution.Name + " integration"
		}
		if err := reg.RegisterGroup(contribution.Name, summary); err != nil {
			return err
		}
	}
	for _, command := range contribution.Commands {
		parts := strings.Split(command.Path, ".")
		for i := 1; i < len(parts); i++ {
			group := contribution.Name + "." + strings.Join(parts[:i], ".")
			if _, exists := reg.Group(group); !exists {
				if err := reg.RegisterGroup(group, strings.ReplaceAll(group, ".", " ")+" commands"); err != nil {
					return err
				}
			}
		}
		args := make([]registry.Arg, 0, len(command.Args))
		for _, arg := range command.Args {
			typ, err := pluginArgType(arg.Type)
			if err != nil {
				return err
			}
			args = append(args, registry.Arg{Name: arg.Name, Flag: arg.Flag, Type: typ, Required: arg.Required, Help: arg.Help})
		}
		declaredArgs := append([]modulemanifest.OperatorArg(nil), command.Args...)
		pluginName, action := contribution.Name, command.Action
		if err := reg.Register(Command{
			Path: pluginName + "." + command.Path, Summary: command.Summary, Args: args,
			Handler: func(_ *Ctx, params registry.Request) (any, error) {
				data := map[string]any{}
				for _, arg := range declaredArgs {
					value, present := params.Params[arg.Name]
					if !present {
						continue
					}
					if arg.Type == "secret-file" {
						secret, err := readSecretFile(params.String(arg.Name), stdin)
						if err != nil {
							return nil, err
						}
						value = secret
					}
					data[arg.Name] = value
				}
				encoded, err := json.Marshal(data)
				if err != nil {
					return nil, err
				}
				raw, err := call.Call("POST", "/api/modules/"+pluginName+"/action", map[string]any{
					"name": pluginName, "action": action, "data": string(encoded),
				})
				if err != nil {
					return nil, err
				}
				var result any
				if err := json.Unmarshal(raw, &result); err != nil {
					return nil, err
				}
				return result, nil
			},
		}); err != nil {
			return err
		}
	}
	// API commands may have parents in the destination registry.
	return nil
}

func pluginArgType(typ string) (registry.ArgType, error) {
	switch typ {
	case "string":
		return registry.String, nil
	case "integer":
		return registry.Int, nil
	case "integer-list":
		return registry.IntegerList, nil
	case "boolean":
		return registry.Bool, nil
	case "secret-file":
		return registry.SecretFile, nil
	default:
		return "", fmt.Errorf("unsupported plugin argument type %q", typ)
	}
}

func readSecretFile(path string, stdin io.Reader) (string, error) {
	var data []byte
	if path == "-" {
		var err error
		data, err = io.ReadAll(io.LimitReader(stdin, 64*1024+1))
		if err != nil {
			return "", err
		}
	} else {
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return "", fmt.Errorf("secret file must be regular and owner-only (0600)")
		}
		file, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, 64*1024+1))
		if err != nil {
			return "", err
		}
	}
	if len(data) > 64*1024 {
		return "", fmt.Errorf("secret file is too large")
	}
	value := strings.TrimRight(string(data), "\r\n")
	if value == "" {
		return "", fmt.Errorf("secret file is empty")
	}
	return value, nil
}
