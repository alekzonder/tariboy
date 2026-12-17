package commands

import (
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

type fakeModules struct {
	installed     string
	grants        []string
	removed       string
	restarted     string
	restartErr    error
	installErr    error
	toggleErr     error
	enabled       string
	disabled      string
	routesFn      func(name string) (map[string]any, error)
	actionFn      func(name string, body map[string]any) (map[string]any, error)
	validateFn    func(name, action string, body map[string]any) error
	applied       []map[string]any
	actionCalls   int
	validateCalls int
	contributions []modulehost.Contribution
}

func (f *fakeModules) Contributions() ([]modulehost.Contribution, error) {
	return f.contributions, nil
}

func (f *fakeModules) ValidateOperatorAction(name, action string, body map[string]any) error {
	f.validateCalls++
	if f.validateFn != nil {
		return f.validateFn(name, action, body)
	}
	return nil
}

func (f *fakeModules) Install(path string, grants ...string) (map[string]any, error) {
	f.installed = path
	f.grants = grants
	if f.installErr != nil {
		return nil, f.installErr
	}
	return map[string]any{"name": "echo", "installed": true}, nil
}
func (f *fakeModules) Enable(name string) (map[string]any, error) {
	if f.toggleErr != nil {
		return nil, f.toggleErr
	}
	f.enabled = name
	return map[string]any{"name": name, "enabled": true, "bundled": true, "capabilities": []string{"scripts"}}, nil
}
func (f *fakeModules) Disable(name string) (map[string]any, error) {
	if f.toggleErr != nil {
		return nil, f.toggleErr
	}
	f.disabled = name
	return map[string]any{"name": name, "enabled": false}, nil
}
func (f *fakeModules) RemoveForOperator(name string, force bool) error {
	f.removed = name
	return nil
}
func (f *fakeModules) Restart(name string) error {
	if f.restartErr != nil {
		return f.restartErr
	}
	f.restarted = name
	return nil
}
func (f *fakeModules) List() ([]map[string]any, error) {
	return []map[string]any{{"name": "echo", "state": "running", "types": []string{"mail-sink"}}}, nil
}
func (f *fakeModules) Inspect(name string) (map[string]any, error) {
	if name != "echo" {
		return nil, errors.New("module not found")
	}
	return map[string]any{"name": "echo", "version": "0.1.0"}, nil
}
func (f *fakeModules) Logs(name string, tail int) ([]string, error) {
	return []string{"line1", "line2"}, nil
}
func (f *fakeModules) ModuleRoutes(name string) (map[string]any, error) {
	if f.routesFn != nil {
		return f.routesFn(name)
	}
	return map[string]any{"routes": map[string]any{}, "has_token": true}, nil
}
func (f *fakeModules) ModuleAction(name string, body map[string]any) (map[string]any, error) {
	f.actionCalls++
	if f.actionFn != nil {
		return f.actionFn(name, body)
	}
	return map[string]any{}, nil
}
func (f *fakeModules) ApplyActionSubscriptions(name string, response map[string]any) error {
	f.applied = append(f.applied, response)
	return nil
}

func TestModuleCommands(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	fp := &fakeModules{}
	c.ModuleHost = fp

	grants := []string{"services.call:data:report.read", "services.call:data:report.list", " ", " padded "}
	if _, err := h(t, "module.install")(c, registry.Params{"path": "/tmp/echo", "grant": grants}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fp.grants, grants) {
		t.Fatal(fp.grants)
	}
	if fp.installed != "/tmp/echo" {
		t.Fatalf("install path = %q", fp.installed)
	}
	ls, err := h(t, "module.ls")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	if ls.(ModuleList).Count != 1 {
		t.Fatalf("ls = %v", ls)
	}
	if _, err := h(t, "module.inspect")(c, registry.Params{"name": "echo"}); err != nil {
		t.Fatal(err)
	}
	logs, _ := h(t, "module.logs")(c, registry.Params{"name": "echo", "tail": 50})
	if len(logs.(ModuleLogs).Lines) != 2 {
		t.Fatalf("logs = %v", logs)
	}
	if _, err := h(t, "module.rm")(c, registry.Params{"name": "echo"}); err != nil {
		t.Fatal(err)
	}
	if fp.removed != "echo" {
		t.Fatalf("removed = %q", fp.removed)
	}
}

// wantUserErr asserts err is an api.UserError with the given code.
func wantUserErr(t *testing.T, err error, code string) {
	t.Helper()
	var ue api.UserError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v (%T), want api.UserError{Code:%q}", err, err, code)
	}
	if ue.Code != code {
		t.Fatalf("err code = %q, want %q", ue.Code, code)
	}
}

// TestModuleTraversalNameRejected proves the CLI-layer guard: rm/logs/inspect
// with a traversing name return api.UserError{Code:"bad_name"} and NEVER reach
// the host (fp.removed stays empty).
func TestModuleTraversalNameRejected(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	fp := &fakeModules{}
	c.ModuleHost = fp

	for _, name := range []string{"../victim", "..", "a/b", "/etc", ""} {
		_, err := h(t, "module.rm")(c, registry.Params{"name": name})
		wantUserErr(t, err, "bad_name")
		_, err = h(t, "module.logs")(c, registry.Params{"name": name})
		wantUserErr(t, err, "bad_name")
		_, err = h(t, "module.inspect")(c, registry.Params{"name": name})
		wantUserErr(t, err, "bad_name")
	}
	if fp.removed != "" {
		t.Fatalf("host Remove reached with a traversing name: %q", fp.removed)
	}
}

// runningModules requires explicit force to remove its process.
type runningModules struct {
	fakeModules
}

func (r *runningModules) RemoveForOperator(name string, force bool) error {
	if !force {
		return modulehost.ErrRunning
	}
	return r.fakeModules.RemoveForOperator(name, force)
}

// TestModuleRmForce proves --force wiring: without --force a running module is
// refused (Code:"running", host untouched); with --force it is removed.
func TestModuleRmForce(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	rp := &runningModules{}
	c.ModuleHost = rp

	_, err := h(t, "module.rm")(c, registry.Params{"name": "echo"})
	wantUserErr(t, err, "running")
	if rp.removed != "" {
		t.Fatalf("running module removed without --force: %q", rp.removed)
	}

	if _, err := h(t, "module.rm")(c, registry.Params{"name": "echo", "force": true}); err != nil {
		t.Fatal(err)
	}
	if rp.removed != "echo" {
		t.Fatalf("removed = %q, want echo", rp.removed)
	}
}

// TestModuleRestart proves the restart handler forwards the name to the host,
// rejects a traversing name before the host is touched, and maps ErrNotFound to
// a clean not_found UserError.
func TestModuleRestart(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	fp := &fakeModules{}
	c.ModuleHost = fp

	res, err := h(t, "module.restart")(c, registry.Params{"name": "echo"})
	if err != nil {
		t.Fatal(err)
	}
	if fp.restarted != "echo" {
		t.Fatalf("restarted = %q, want echo", fp.restarted)
	}
	if res.(ModuleRestarted).Restarted != "echo" {
		t.Fatalf("res = %v", res)
	}

	// A traversing name is refused at the CLI guard, never reaching the host.
	fp.restarted = ""
	_, err = h(t, "module.restart")(c, registry.Params{"name": "../victim"})
	wantUserErr(t, err, "bad_name")
	if fp.restarted != "" {
		t.Fatalf("host Restart reached with a traversing name: %q", fp.restarted)
	}

	// ErrNotFound from the host becomes a clean not_found UserError.
	c.ModuleHost = &fakeModules{restartErr: modulehost.ErrNotFound}
	_, err = h(t, "module.restart")(c, registry.Params{"name": "ghost"})
	wantUserErr(t, err, "not_found")

	// Any other host error becomes restart_failed.
	c.ModuleHost = &fakeModules{restartErr: errors.New("boom")}
	_, err = h(t, "module.restart")(c, registry.Params{"name": "echo"})
	wantUserErr(t, err, "restart_failed")
}

// TestModuleEnableDisable proves both handlers forward the name, return the
// module view, refuse a traversing name and map ErrNotFound to not_found.
func TestModuleEnableDisable(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	fp := &fakeModules{}
	c.ModuleHost = fp

	res, err := h(t, "module.enable")(c, registry.Params{"name": "scripts"})
	if err != nil {
		t.Fatal(err)
	}
	view := res.(ModuleView)
	if fp.enabled != "scripts" || !view.Enabled || !view.Bundled || len(view.Capabilities) != 1 {
		t.Fatalf("enable forwarded %q, view %+v", fp.enabled, view)
	}
	res, err = h(t, "module.disable")(c, registry.Params{"name": "scripts"})
	if err != nil {
		t.Fatal(err)
	}
	if fp.disabled != "scripts" || res.(ModuleView).Enabled {
		t.Fatalf("disable forwarded %q, view %+v", fp.disabled, res)
	}
	for _, path := range []string{"module.enable", "module.disable"} {
		_, err = h(t, path)(c, registry.Params{"name": "../victim"})
		wantUserErr(t, err, "bad_name")
	}
	c.ModuleHost = &fakeModules{toggleErr: modulehost.ErrNotFound}
	for _, path := range []string{"module.enable", "module.disable"} {
		_, err = h(t, path)(c, registry.Params{"name": "ghost"})
		wantUserErr(t, err, "not_found")
	}
	c.ModuleHost = &fakeModules{toggleErr: errors.New("boom")}
	_, err = h(t, "module.enable")(c, registry.Params{"name": "echo"})
	wantUserErr(t, err, "enable_failed")
	_, err = h(t, "module.disable")(c, registry.Params{"name": "echo"})
	wantUserErr(t, err, "disable_failed")
}

// An install check that fails with an api.UserError keeps its code and
// status; any other install error stays install_failed.
func TestModuleInstallKeepsCheckErrors(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	c.ModuleHost = &fakeModules{installErr: api.UserError{Code: "permission_denied", Status: 403, Msg: "no"}}
	_, err := h(t, "module.install")(c, registry.Params{"path": "/tmp/x"})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != 403 {
		t.Fatalf("err = %#v, want permission_denied 403", err)
	}
	c.ModuleHost = &fakeModules{installErr: errors.New("boom")}
	_, err = h(t, "module.install")(c, registry.Params{"path": "/tmp/x"})
	wantUserErr(t, err, "install_failed")
}

// A real host refuses an external module that asks for agents.runtime with
// 403 permission_denied.
func TestModuleInstallRejectsExternalAgentsRuntime(t *testing.T) {
	t.Parallel()
	f := newModulesMiscFixture(t)
	src := filepath.Join(t.TempDir(), "ext")
	writeModulePackage(t, src, `{"name":"ext","version":"1.0.0","protocol_version":2,"exec":"run.sh","permissions":["agents.runtime"]}`)
	_, err := h(t, "module.install")(f.c, registry.Params{"path": src})
	var ue api.UserError
	if !errors.As(err, &ue) || ue.Code != "permission_denied" || ue.Status != http.StatusForbidden {
		t.Fatalf("err = %#v, want permission_denied 403", err)
	}
}

// TestModuleActionForwards proves --data is forwarded as an opaque object with
// only the positional action added by core.
func TestModuleActionForwards(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	var got map[string]any
	c.ModuleHost = &fakeModules{
		actionFn: func(name string, body map[string]any) (map[string]any, error) {
			if name != "messenger-provider" {
				t.Fatalf("forwarded to %q", name)
			}
			got = body
			return map[string]any{
				"result":        map[string]any{"channel": "chat:orders"},
				"subscriptions": map[string]any{"add": []any{"chat:orders"}},
			}, nil
		},
	}
	res, err := h(t, "module.action")(c, registry.Params{
		"name": "messenger-provider", "action": "bind",
		"data": `{"channel":"chat:orders","external_id":"c-1"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["action"] != "bind" || got["external_id"] != "c-1" || got["channel"] != "chat:orders" {
		t.Fatalf("forwarded body = %v", got)
	}
	if res.(ModuleActionResult).Value.(map[string]any)["channel"] != "chat:orders" {
		t.Fatalf("res = %v", res)
	}
}

func TestModuleActionRejectsMalformedDataBeforeCallingModule(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	fp := &fakeModules{}
	c.ModuleHost = fp
	for _, data := range []string{`{`, `[]`, `{"action":"override"}`} {
		_, err := h(t, "module.action")(c, registry.Params{
			"name": "messenger-provider", "action": "bind", "data": data,
		})
		wantUserErr(t, err, "bad_data")
	}
	if fp.actionCalls != 0 {
		t.Fatalf("module called %d times", fp.actionCalls)
	}
}

func TestModuleActionRejectsManifestInvalidDataBeforeCallingModule(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	fp := &fakeModules{validateFn: func(_, _ string, body map[string]any) error {
		if _, found := body["admin"]; found {
			return errors.New("field admin is not declared")
		}
		return nil
	}}
	c.ModuleHost = fp
	_, err := h(t, "module.action")(c, registry.Params{
		"name": "telegram", "action": "configure", "data": `{"admin":true}`,
	})
	wantUserErr(t, err, "bad_action_data")
	if fp.validateCalls != 1 || fp.actionCalls != 0 {
		t.Fatalf("validate calls=%d action calls=%d", fp.validateCalls, fp.actionCalls)
	}
}

// TestModuleActionMapsErrors proves host/module errors become clean UserErrors.
func TestModuleActionMapsErrors(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)

	c.ModuleHost = &fakeModules{actionFn: func(string, map[string]any) (map[string]any, error) {
		return nil, modulehost.ErrNotRunning
	}}
	_, err := h(t, "module.action")(c, registry.Params{"name": "messenger", "action": "bind"})
	wantUserErr(t, err, "not_running")

	c.ModuleHost = &fakeModules{actionFn: func(string, map[string]any) (map[string]any, error) {
		return nil, &modulehost.ActionError{Status: 409, Code: "no_token"}
	}}
	_, err = h(t, "module.action")(c, registry.Params{"name": "messenger", "action": "create"})
	wantUserErr(t, err, "no_token")
}

// TestModuleRoutesForwards proves the routes handler forwards to the host.
func TestModuleRoutesForwards(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	c.ModuleHost = &fakeModules{routesFn: func(name string) (map[string]any, error) {
		return map[string]any{"routes": map[string]any{"c1": "chat:orders"}, "has_token": false}, nil
	}}
	res, err := h(t, "module.routes")(c, registry.Params{"name": "messenger"})
	if err != nil {
		t.Fatal(err)
	}
	if res.(ModuleRoutes).Body["has_token"] != false {
		t.Fatalf("res = %v", res)
	}
}

func TestModuleContributionsForwardsSafeManifestData(t *testing.T) {
	t.Parallel()
	c, _, _ := ctxWithStore(t)
	c.ModuleHost = &fakeModules{contributions: []modulehost.Contribution{{
		Name:     "telegram",
		Commands: []modulehost.OperatorCommand{{Path: "status", Summary: "Show status", Action: "status"}},
		Settings: &modulehost.SettingsContribution{Title: "Telegram"},
	}}}
	res, err := h(t, "module.contributions")(c, registry.Params{})
	if err != nil {
		t.Fatal(err)
	}
	got := res.(ModuleContributionList).Modules
	if len(got) != 1 || got[0].Name != "telegram" || got[0].Commands[0].Action != "status" {
		t.Fatalf("contributions = %+v", got)
	}
}
