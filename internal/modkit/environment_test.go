package modkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/moduleapi"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/sdk/modkit"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestRuntimeEnvironmentUnix(t *testing.T) {
	t.Parallel()
	reg := modulehost.NewTokenRegistry(nil)
	token, err := reg.Mint(modulehost.Identity{Name: "worker", Protocol: 2, Bundled: true, Permissions: []string{modproto.PermRuntimeEnvironment}})
	if err != nil {
		t.Fatal(err)
	}
	const dir = "/work/\xff"
	want := []string{"EMPTY=", "A=one=two\nthree", "\xff=\xfe", "A=last"}
	api := moduleapi.New(moduleapi.Config{Tokens: reg, Environment: func(ctx context.Context, name string) (string, []string, error) {
		switch name {
		case "":
			return "", want, nil
		case "alice":
			return dir, want, nil
		case "missing":
			return "", nil, agent.ErrNotFound
		default:
			return "", nil, &modproto.LaunchError{AgentDir: dir, Msg: "private-marker"}
		}
	}})
	defer api.StopOperations()
	client := modkit.NewClient(serveUnix(t, api), token)
	if got, err := client.GlobalShellEnv(t.Context()); err != nil || !slices.Equal(got, want) {
		t.Error("wrong global environment")
	}
	if cwd, got, err := client.ScriptRuntime(t.Context(), "alice"); err != nil || cwd != dir || !slices.Equal(got, want) {
		t.Error("wrong agent environment")
	}
	for name, msg := range map[string]string{"missing": "agent not found", "broken": "could not prepare script environment"} {
		cwd, got, err := client.ScriptRuntime(t.Context(), name)
		assertEnvironmentError(t, cwd, got, err, msg)
	}
}

func assertEnvironmentError(t *testing.T, cwd string, env []string, err error, wantLaunch string) {
	t.Helper()
	var launch *modproto.LaunchError
	if err == nil || cwd != "" || env != nil || strings.Contains(fmt.Sprintf("%#v %v", err, err), "private-marker") {
		t.Fatal("accepted untrusted response, returned partial data or exposed a diagnostic")
	}
	if errors.As(err, &launch) != (wantLaunch != "") || launch != nil && (launch.AgentDir != "" || launch.Msg != wantLaunch) {
		t.Error("wrong environment failure classification or unsafe launch error")
	}
}
