package commands

import (
	"encoding/json"
	"errors"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/plugins"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

func requirePlugins(c *dispatch.Ctx) (dispatch.PluginControl, error) {
	if c.Plugins == nil {
		return nil, api.UserError{Code: "no_plugin_host", Msg: "module host is not available"}
	}
	return c.Plugins, nil
}

// embeddedRefuser is the plugin host's check of a module the daemon serves
// in its own process (plugins.Host.RefuseEmbedded).
type embeddedRefuser interface {
	RefuseEmbedded(name string) error
}

// checkNamedPlugin checks the name a lifecycle command acts on: an invalid
// name is 400 bad_name, and a module the daemon serves in its own process is
// 409 module_embedded, before any precondition of the command itself.
func checkNamedPlugin(pc dispatch.PluginControl, name string) error {
	if err := checkPluginName(name); err != nil {
		return err
	}
	if r, ok := pc.(embeddedRefuser); ok {
		return r.RefuseEmbedded(name)
	}
	return nil
}

// checkPluginName rejects a traversing/invalid name at the CLI layer with a
// clean 400 (bad_name), before any host primitive runs. This mirrors the
// primitive-level guard in plugins.Host so a bad name is refused in depth.
func checkPluginName(name string) error {
	if !plugins.ValidName(name) {
		return api.UserError{Code: "bad_name", Msg: "invalid module name " + name}
	}
	return nil
}

func pluginInstall() dispatch.Command {
	return registry.WithResult[PluginInstallResult](dispatch.Command{
		Path:    "module.install",
		Summary: "Install and start a module from a directory with module.json",
		Args: []registry.Arg{
			{Name: "path", Type: registry.String, Required: true, Help: "path to the module directory (daemon-accessible)"},
			{Name: "grant", Flag: "grant", Type: registry.String, Repeatable: true, Help: "approve one declared permission (repeat for each required grant)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/modules"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			path := p.String("path")
			if path == "" {
				return nil, api.UserError{Code: "missing_path", Msg: "path is required"}
			}
			res, err := pc.Install(path, p.ExactStrings("grant")...)
			if err != nil {
				// An install check (permission_denied, name_reserved,
				// capability_conflict, requires_unmet) keeps its code and status.
				var ue api.UserError
				if errors.As(err, &ue) {
					return nil, ue
				}
				return nil, api.UserError{Code: "install_failed", Msg: err.Error()}
			}
			return pluginResult[PluginInstallResult](res)
		},
	})
}

func pluginLs() dispatch.Command {
	return registry.WithResult[PluginList](dispatch.Command{
		Path:    "module.ls",
		Summary: "List installed modules (name/version/types/state/health)",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/modules"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			list, err := pc.List()
			if err != nil {
				return nil, err
			}
			items, err := pluginResult[[]PluginSummary](list)
			if err != nil {
				return nil, err
			}
			return PluginList{Plugins: items, Count: len(items)}, nil
		},
	})
}

type pluginContributionsControl interface {
	Contributions() ([]plugins.Contribution, error)
}

func pluginContributions() dispatch.Command {
	return registry.WithResult[PluginContributionList](dispatch.Command{
		Path:    "module.contributions",
		Summary: "List enabled module CLI and settings contributions",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/module-contributions"},
		Handler: func(c *dispatch.Ctx, _ registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			contributor, ok := pc.(pluginContributionsControl)
			if !ok {
				return nil, api.UserError{Code: "no_plugin_contributions", Msg: "module host does not support contributions"}
			}
			items, err := contributor.Contributions()
			if err != nil {
				return nil, api.UserError{Code: "contributions_failed", Msg: err.Error()}
			}
			result := pluginContributionList(items)
			if c.CommandSets != nil {
				result.CommandSets = c.CommandSets()
			}
			return result, nil
		},
	})
}

func pluginInspect() dispatch.Command {
	return registry.WithResult[PluginView](dispatch.Command{
		Path:    "module.inspect",
		Summary: "Show one module's manifest, state and socket",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "module name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/modules/{name}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkPluginName(name); err != nil {
				return nil, err
			}
			res, err := pc.Inspect(name)
			if err != nil {
				if errors.Is(err, plugins.ErrNotFound) {
					return nil, api.UserError{Code: "not_found", Msg: "module " + name + " not found"}
				}
				return nil, api.UserError{Code: "inspect_failed", Msg: err.Error()}
			}
			return pluginResult[PluginView](res)
		},
	})
}

func pluginRm() dispatch.Command {
	return registry.WithResult[PluginRemoved](dispatch.Command{
		Path:    "module.rm",
		Summary: "Stop and remove a module",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "module name"},
			{Name: "force", Flag: "force", Short: "f", Type: registry.Bool, Help: "stop and remove even if running"},
		},
		HTTP: &registry.HTTPRoute{Method: "DELETE", Path: "/api/modules/{name}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkNamedPlugin(pc, name); err != nil {
				return nil, err
			}
			if err := pc.RemoveForOperator(name, p.Bool("force")); err != nil {
				if errors.Is(err, plugins.ErrRunning) {
					return nil, api.UserError{Code: "running", Msg: "module " + name + " is running; use --force"}
				}
				return nil, api.UserError{Code: "rm_failed", Msg: err.Error()}
			}
			return PluginRemoved{Removed: name}, nil
		},
	})
}

func pluginRestart() dispatch.Command {
	return registry.WithResult[PluginRestarted](dispatch.Command{
		Path:    "module.restart",
		Summary: "Restart a single module in place (stop + start) without touching others",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "module name"}},
		HTTP:    &registry.HTTPRoute{Method: "POST", Path: "/api/modules/{name}/restart"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkNamedPlugin(pc, name); err != nil {
				return nil, err
			}
			if err := pc.Restart(name); err != nil {
				if errors.Is(err, plugins.ErrNotFound) {
					return nil, api.UserError{Code: "not_found", Msg: "module " + name + " not found"}
				}
				return nil, api.UserError{Code: "restart_failed", Msg: err.Error()}
			}
			return PluginRestarted{Restarted: name}, nil
		},
	})
}

func pluginEnable() dispatch.Command {
	return pluginToggle("module.enable", "Enable a module and start it; the state survives a daemon restart",
		"/api/modules/{name}/enable", "enable_failed", dispatch.PluginControl.Enable)
}

func pluginDisable() dispatch.Command {
	return pluginToggle("module.disable", "Disable a module and stop it, keeping its data; the state survives a daemon restart",
		"/api/modules/{name}/disable", "disable_failed", dispatch.PluginControl.Disable)
}

// pluginToggle is module.enable or module.disable: it calls toggle on the host
// and returns the plugin view.
func pluginToggle(path, summary, route, failCode string, toggle func(dispatch.PluginControl, string) (map[string]any, error)) dispatch.Command {
	return registry.WithResult[PluginView](dispatch.Command{
		Path:    path,
		Summary: summary,
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "module name"}},
		HTTP:    &registry.HTTPRoute{Method: "POST", Path: route},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkNamedPlugin(pc, name); err != nil {
				return nil, err
			}
			res, err := toggle(pc, name)
			if err != nil {
				if errors.Is(err, plugins.ErrNotFound) {
					return nil, api.UserError{Code: "not_found", Msg: "module " + name + " not found"}
				}
				var ue api.UserError
				if errors.As(err, &ue) {
					return nil, ue
				}
				return nil, api.UserError{Code: failCode, Msg: err.Error()}
			}
			return pluginResult[PluginView](res)
		},
	})
}

func pluginLogs() dispatch.Command {
	return registry.WithResult[PluginLogs](dispatch.Command{
		Path:    "module.logs",
		Summary: "Show captured module stdout/stderr",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "module name"},
			{Name: "tail", Flag: "tail", Short: "t", Type: registry.Int, Help: "last N lines (default 200)"},
		},
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/modules/{name}/logs"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkNamedPlugin(pc, name); err != nil {
				return nil, err
			}
			lines, err := pc.Logs(name, p.IntOr("tail", 200))
			if err != nil {
				return nil, err
			}
			return PluginLogs{Lines: lines, Count: len(lines)}, nil
		},
	})
}

func pluginRoutes() dispatch.Command {
	return registry.WithResult[PluginRoutes](dispatch.Command{
		Path:    "module.routes",
		Summary: "Show a module's external routes, such as its chat bindings",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "module name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/modules/{name}/routes"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkNamedPlugin(pc, name); err != nil {
				return nil, err
			}
			res, err := pc.PluginRoutes(name)
			if err != nil {
				return nil, pluginActionErr(name, err)
			}
			return PluginRoutes{Body: res}, nil
		},
	})
}

func pluginAction() dispatch.Command {
	return registry.WithResult[PluginActionResult](dispatch.Command{
		Path:    "module.action",
		Summary: "Invoke a generic action on a running module",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "module name"},
			{Name: "action", Type: registry.String, Required: true, Help: "module-defined action name"},
			{Name: "data", Flag: "data", Type: registry.String, Help: "module-defined JSON object (default {})"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/modules/{name}/action"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			pc, err := requirePlugins(c)
			if err != nil {
				return nil, err
			}
			name := p.String("name")
			if err := checkNamedPlugin(pc, name); err != nil {
				return nil, err
			}
			action := p.String("action")
			if action == "" {
				return nil, api.UserError{Code: "missing_action", Msg: "action is required"}
			}
			raw := p.String("data")
			if raw == "" {
				raw = "{}"
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(raw), &body); err != nil || body == nil {
				return nil, api.UserError{Code: "bad_data", Msg: "data must be a JSON object"}
			}
			if _, exists := body["action"]; exists {
				return nil, api.UserError{Code: "bad_data", Msg: "data must not contain action"}
			}
			if validator, ok := pc.(interface {
				ValidateOperatorAction(name, action string, body map[string]any) error
			}); ok {
				if err := validator.ValidateOperatorAction(name, action, body); err != nil {
					return nil, api.UserError{Code: "bad_action_data", Msg: err.Error()}
				}
			}
			body["action"] = action
			res, err := pc.PluginAction(name, body)
			if err != nil {
				return nil, pluginActionErr(name, err)
			}
			return pluginActionResult(res), nil
		},
	})
}

// pluginActionErr maps host/plugin errors to clean UserErrors for the API.
func pluginActionErr(name string, err error) error {
	if errors.Is(err, plugins.ErrNotRunning) {
		return api.UserError{Code: "not_running", Msg: "module " + name + " is not running"}
	}
	var ae *plugins.ActionError
	if errors.As(err, &ae) {
		code := ae.Code
		if code == "" {
			code = "action_failed"
		}
		return api.UserError{Code: code, Msg: "module action failed: " + code}
	}
	return api.UserError{Code: "action_failed", Msg: err.Error()}
}
