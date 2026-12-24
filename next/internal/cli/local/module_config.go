package local

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"

	"github.com/alekzonder/tariboy/next/core"
	"github.com/alekzonder/tariboy/next/internal/cli/output"
	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/moduleproto/moduleconfig"
)

func ModuleConfig(ctx context.Context, base, command string, p map[string]any, machine bool, in io.Reader, out, diagnostics io.Writer) error {
	name := p["name"].(string)
	assets, err := core.ReadInstalledAsset(ctx, base, name, "config")
	if err != nil {
		return dk.New("module_config_unavailable", "Check the local module name, installation and config assets").WithCause(err)
	}
	schema, err := fs.ReadFile(assets, "schema.json")
	if err != nil {
		return dk.New("module_schema_missing", "Missing assets/config/schema.json").WithCause(err)
	}
	file, err := moduleconfig.Open(base, name, schema)
	if err != nil {
		return moduleConfigError(name, err)
	}
	defer file.Close()
	var result any = map[string]string{"restart": "tariboy module restart " + name}
	switch command {
	case "module.config.get", "module.config.validate":
		result, err = file.Get()
		if command == "module.config.validate" {
			result = map[string]bool{"valid": true}
		}
	case "module.config.set":
		err = file.Set(p["key"].(string), p["value"].(string))
	case "module.config.edit":
		err = file.Edit(func(path string) error {
			editor := os.Getenv("VISUAL")
			if editor == "" {
				editor = os.Getenv("EDITOR")
			}
			if editor == "" {
				editor = "vi"
			}
			cmd := exec.CommandContext(ctx, editor, path)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = in, diagnostics, diagnostics
			return cmd.Run()
		})
	}
	if err != nil {
		return moduleConfigError(name, err)
	}
	return output.New(out, machine, false, nil).Encode(result)
}

func moduleConfigError(name string, err error) error {
	if invalid, ok := errors.AsType[*moduleconfig.ValidationError](err); ok {
		return dk.New("module_config_invalid", invalid.Message).WithField(invalid.Field).WithHint("Check the module settings with tariboy module config edit " + name).WithCause(err)
	}
	return dk.New("module_config_unavailable", "Unable to access module settings").WithHint("Check file ownership, permissions and editor settings.").WithCause(err)
}
