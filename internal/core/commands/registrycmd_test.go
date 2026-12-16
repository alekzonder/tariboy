package commands

import (
	"errors"
	"io"
	"path/filepath"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func TestPushPullLoginRegisteredAndCLILocal(t *testing.T) {
	t.Parallel()
	reg := BuildRegistry()
	c := &dispatch.Ctx{BaseDir: t.TempDir()}
	params := registry.Params{
		"registry":   "https://registry.invalid",
		"ref":        "sample:latest",
		"token-file": filepath.Join(c.BaseDir, "missing"),
	}
	for _, path := range []string{"push", "pull", "login"} {
		cmd, ok := reg.Get(path)
		if !ok {
			t.Fatalf("%s not registered", path)
		}
		if cmd.HTTP != nil {
			t.Fatalf("%s must be CLI-local (HTTP == nil)", path)
		}
		if cmd.Handler == nil || cmd.Local != nil {
			t.Fatalf("%s must use a regular handler", path)
		}
		_, err := registry.Call(c, t.Context(), cmd, params)
		var userErr api.UserError
		if !errors.As(err, &userErr) || userErr.Code != "cli_only" {
			t.Errorf("%s returned %v, want cli_only before reading local files", path, err)
		}
	}
}

func TestComposeReservedInDaemon(t *testing.T) {
	t.Parallel()
	reg := BuildRegistry()
	c := &dispatch.Ctx{Out: io.Discard, ErrOut: io.Discard}
	params := registry.Params{"file": filepath.Join(t.TempDir(), "missing"), "member": "dev"}
	for _, verb := range []string{"up", "down", "start", "stop", "restart", "kill", "exec", "ps", "status", "logs", "build", "rm", "validate", "pack", "unpack", "archive", "import"} {
		path := "compose." + verb
		cmd, ok := reg.Get(path)
		if !ok || cmd.CLIHidden || cmd.HTTP != nil || cmd.Handler != nil || cmd.Local == nil {
			t.Fatalf("%s must be visible and local only", path)
		}
		_, err := registry.CallLocal(c, t.Context(), cmd, params)
		var userErr api.UserError
		if !errors.As(err, &userErr) || userErr.Code != "cli_only" {
			t.Errorf("%s returned %v, want cli_only before reading local files", path, err)
		}
	}
}
