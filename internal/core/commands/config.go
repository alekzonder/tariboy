package commands

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/fsbrowser"
	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/paths"
	"github.com/alekzonder/tariboy/internal/core/plugincaps"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// resolveCwd expands a user-supplied agent cwd to an absolute path before
// agent.ValidateCwd checks it (ValidateCwd itself only accepts an already-
// absolute path and leaves expansion to the caller). Rules:
//   - empty stays empty — the agent falls back to its managed workdir;
//   - an absolute path is honored as-is;
//   - a leading "~"/"~/" and any relative path resolve against the daemon's
//     filesystem root (TARIBOY_FS_ROOT, else the daemon user's $HOME) — the
//     SAME root the UI cwd picker (fsbrowser) browses, so "tmp/" selected there
//     becomes $HOME/tmp.
//
// Existence + is-directory validation stays in ValidateCwd, which runs on the
// resolved path.
func resolveCwd(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", nil
	}
	switch {
	case p == "~":
		p = ""
	case strings.HasPrefix(p, "~/"):
		p = p[2:]
	}
	if p != "" && filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	root, err := fsbrowser.Root()
	if err != nil {
		return "", err
	}
	if p == "" {
		return root, nil
	}
	return filepath.Clean(filepath.Join(root, p)), nil
}

// ensureCwd validates a resolved cwd as agent.ValidateCwd does. With create it
// first makes a missing absolute path (and its parents); a path that exists as
// a file still fails validation. Errors are bad_cwd.
func ensureCwd(path string, create bool) error {
	if create && path != "" && filepath.IsAbs(path) {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return api.UserError{Code: "bad_cwd", Msg: err.Error()}
			}
		}
	}
	if err := agent.ValidateCwd(path); err != nil {
		return api.UserError{Code: "bad_cwd", Msg: err.Error()}
	}
	return nil
}

// agentCwd gets or sets the agent working directory. Omitting `value` reads it;
// an empty value clears it (falls back to the workdir). The value must be a
// fully-resolved absolute path to an existing directory, or a missing one with
// create set ($CWD/$HOME/~ are the caller's to expand). A new value applies on
// the next iteration.
func agentCwd() dispatch.Command {
	return registry.WithResult[AgentCwdResult](dispatch.Command{
		Path:    "agent.cwd",
		Summary: "Get or set the agent working directory (omit value to read, empty to clear); applies next iteration",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "new cwd, absolute path (omit to read, empty to clear)"},
			{Name: "create", Flag: "create", Type: registry.Bool, Help: "create the directory if it does not exist"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/cwd"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if p.Has("value") {
				v, err := resolveCwd(p.String("value"))
				if err != nil {
					return nil, api.UserError{Code: "bad_cwd", Msg: err.Error()}
				}
				if err := ensureCwd(v, p.Bool("create")); err != nil {
					return nil, err
				}
				a.Cwd = v
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentCwdResult{Name: a.Name, Cwd: a.Cwd}, nil
		},
	})
}

// agentModel gets or sets the agent's model. Omitting `value` reads it. A new
// value is persisted to the agent record and picked up on the next iteration.
func agentModel() dispatch.Command {
	return registry.WithResult[AgentModelResult](dispatch.Command{
		Path:    "agent.model",
		Summary: "Get or set the agent model (omit value to read); applies next iteration",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "new model (omit to read)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/model"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if v := p.String("value"); v != "" {
				a.Model = v
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentModelResult{Name: a.Name, Model: a.Model}, nil
		},
	})
}

// agentEffort gets or sets the agent's effort. Same semantics as agentModel.
func agentEffort() dispatch.Command {
	return registry.WithResult[AgentEffortResult](dispatch.Command{
		Path:    "agent.effort",
		Summary: "Get or set the agent effort (omit value to read); applies next iteration",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "new effort (omit to read)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/effort"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if v := p.String("value"); v != "" {
				a.Effort = v
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentEffortResult{Name: a.Name, Effort: a.Effort}, nil
		},
	})
}

func agentMessageSetting(path, field string) dispatch.Command {
	cmd := dispatch.Command{
		Path:    path,
		Summary: "Set the agent " + strings.ReplaceAll(field, "_", " "),
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.Int, Required: true, Help: "positive whole number"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/messages/" + strings.TrimPrefix(path, "agent.messages.")},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			value, err := intAtLeast(p.Params, "value", "bad_"+field, 1)
			if err != nil {
				return nil, err
			}
			var result any = AgentMessagesMaxQueue{Name: a.Name, MessagesMaxQueue: value}
			if field == "messages_batch" {
				a.MessagesBatch = value
				result = AgentMessagesBatch{Name: a.Name, MessagesBatch: value}
			} else {
				a.MessagesMaxQueue = value
			}
			if err := agentStore(c).Update(a); err != nil {
				return nil, err
			}
			if control, ok := c.Control.(dispatch.LoopConfigControl); ok {
				control.RefreshLoopConfig(a.Name)
			}
			return result, nil
		},
	}
	if field == "messages_batch" {
		return registry.WithResult[AgentMessagesBatch](cmd)
	}
	return registry.WithResult[AgentMessagesMaxQueue](cmd)
}

// agentAlias sets (POST) the agent's display alias. Omit value to read; empty
// clears it. Persisted via the owned SetAlias setter (not Store.Update).
func agentAlias() dispatch.Command {
	return registry.WithResult[AgentAliasResult](dispatch.Command{
		Path:    "agent.alias.set",
		Summary: "Get or set the agent display alias (omit value to read, empty to clear)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "new alias (omit to read, empty to clear)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/alias"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if p.Has("value") {
				a.Alias = p.String("value")
				if err := agentStore(c).SetAlias(a.Name, a.Alias); err != nil {
					return nil, err
				}
			}
			return AgentAliasResult{Name: a.Name, Alias: a.Alias}, nil
		},
	})
}

// agentAliasGet is the GET half of the alias route (same path, GET method).
func agentAliasGet() dispatch.Command {
	return registry.WithResult[AgentAliasResult](dispatch.Command{
		Path:    "agent.alias.get",
		Summary: "Read the agent display alias",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/alias"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			return AgentAliasResult{Name: a.Name, Alias: a.Alias}, nil
		},
	})
}

// agentNotes sets (POST) the agent's free-form notes. Omit value to read; empty
// clears it. Persisted via the owned SetNotes setter (not Store.Update).
func agentNotes() dispatch.Command {
	return registry.WithResult[AgentNotesResult](dispatch.Command{
		Path:    "agent.notes.set",
		Summary: "Get or set the agent notes (omit value to read, empty to clear)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "new notes (omit to read, empty to clear)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/notes"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if p.Has("value") {
				a.Notes = p.String("value")
				if err := agentStore(c).SetNotes(a.Name, a.Notes); err != nil {
					return nil, err
				}
			}
			return AgentNotesResult{Name: a.Name, Notes: a.Notes}, nil
		},
	})
}

// agentNotesGet is the GET half of the notes route (same path, GET method).
func agentNotesGet() dispatch.Command {
	return registry.WithResult[AgentNotesResult](dispatch.Command{
		Path:    "agent.notes.get",
		Summary: "Read the agent notes",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/notes"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			return AgentNotesResult{Name: a.Name, Notes: a.Notes}, nil
		},
	})
}

// hexColorRe matches a canonical 6-digit hex color with a leading '#', e.g.
// "#4f8cff" (case-insensitive). This is the single source of truth for a valid
// color and matches the frontend's isValidHex (ui/src/lib/utils.ts) exactly;
// native only ever emits 6-digit hex, so 3-digit shorthand is intentionally
// rejected to keep backend and UI validation in lockstep.
var hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// isValidHex reports whether s is a valid #rrggbb hex color.
func isValidHex(s string) bool { return hexColorRe.MatchString(s) }

// agentColor sets (POST) the agent's accent color. Omit value to read; empty
// clears it. A non-empty value must be a valid #rrggbb hex string.
// Persisted via the owned SetColor setter (not Store.Update).
func agentColor() dispatch.Command {
	return registry.WithResult[AgentColorResult](dispatch.Command{
		Path:    "agent.color.set",
		Summary: "Get or set the agent accent color (omit value to read, empty to clear)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "hex color #rrggbb (omit to read, empty to clear)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/color"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if p.Has("value") {
				color := p.String("value")
				if color != "" && !isValidHex(color) {
					return nil, api.UserError{Code: "bad_value", Msg: "value must be a hex color like #4f8cff"}
				}
				a.Color = color
				if err := agentStore(c).SetColor(a.Name, a.Color); err != nil {
					return nil, err
				}
			}
			return AgentColorResult{Name: a.Name, Color: a.Color}, nil
		},
	})
}

// agentColorGet is the GET half of the color route (same path, GET method).
func agentColorGet() dispatch.Command {
	return registry.WithResult[AgentColorResult](dispatch.Command{
		Path:    "agent.color.get",
		Summary: "Read the agent accent color",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/color"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			return AgentColorResult{Name: a.Name, Color: a.Color}, nil
		},
	})
}

// agentInteractive gets or sets interactive (tmux TUI) mode. This changes the
// harness launch mode, so it only takes effect on the next (re)launch — callers
// restart the agent to apply it.
func agentInteractive() dispatch.Command {
	return registry.WithResult[AgentInteractiveResult](dispatch.Command{
		Path:    "agent.interactive",
		Summary: "Get or set interactive mode (bool); restart the agent to apply",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.Bool, Help: "true/false (omit to read)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/interactive"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if b, ok := p.OptBool("value"); ok {
				a.Interactive = b
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentInteractiveResult{Name: a.Name, Interactive: a.Interactive}, nil
		},
	})
}

// agentEnv gets or replaces the agent's environment. The loop reads it when it
// builds each iteration launch, so a new value applies from the next iteration
// without a restart.
func agentEnv() dispatch.Command {
	return registry.WithResult[AgentEnvResult](dispatch.Command{
		Path:    "agent.env",
		Summary: "Get or replace the agent environment (omit value to read); applies from the next iteration",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "comma-separated K=V env pairs that replace the env (omit to read)", Schema: map[string]any{"oneOf": []any{
				map[string]any{"type": "string"},
				map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			}}},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/env"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if p.Has("value") {
				env, err := parseAgentEnv(p.Params["value"])
				if err != nil {
					return nil, api.UserError{Code: "bad_env", Msg: err.Error()}
				}
				a.Env = env
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentEnvResult{Name: a.Name, Env: envView(a.Env)}, nil
		},
	})
}

// agentPlugins gets or replaces the agent's plugin list. The loop reads it
// before each iteration, so a new value applies from the next iteration and
// the running one keeps its plugins. A schema-v2 image carries the skills of
// its plugins, so the list may only hold plugins of the agent's active image;
// a new image (agent.image.set or a rebuild of its ref) resets the list.
func agentPlugins() dispatch.Command {
	return registry.WithResult[AgentPluginsResult](dispatch.Command{
		Path:    "agent.plugins",
		Summary: "Get or replace the agent plugin list (omit value to read); applies from the next iteration",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "comma-separated plugins that replace the list, each a plugin of the agent's image (omit to read)", Schema: map[string]any{"oneOf": []any{
				map[string]any{"type": "string"},
				map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}}},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/plugins"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if p.Has("value") {
				requested, err := parseAgentPlugins(p.Params["value"])
				if err != nil {
					return nil, api.UserError{Code: "bad_plugins", Msg: err.Error(), Status: http.StatusBadRequest}
				}
				if a.Plugins, err = validAgentPlugins(c, a, requested); err != nil {
					return nil, err
				}
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentPluginsResult{Name: a.Name, Plugins: append([]string{}, a.Plugins...)}, nil
		},
	})
}

// validAgentPlugins checks requested against the agent's active image, as
// agent.run does: a schema-v2 list is exact and must be a subset of the image
// plugins; a schema-v1 list joins the core plugins.
func validAgentPlugins(c *dispatch.Ctx, a agent.Agent, requested []string) ([]string, error) {
	ref, err := image.ParseRef(a.ImageRef)
	if err != nil {
		return nil, api.UserError{Code: "bad_ref", Msg: err.Error(), Status: http.StatusBadRequest}
	}
	manifest, err := imageStore(c).InspectPinned(ref, a.ImageDigest)
	if err != nil {
		return nil, api.UserError{Code: "image_not_found", Msg: err.Error(), Status: http.StatusNotFound}
	}
	resolver := imagePluginResolver(c, paths.Paths{Base: c.BaseDir}.PluginsDir())
	if image.IsLegacyV1(manifest) {
		resolved, err := plugincaps.ResolveWithExternal(requested, resolver)
		if err != nil {
			return nil, api.UserError{Code: "bad_plugins", Msg: err.Error(), Status: http.StatusBadRequest}
		}
		return resolved, nil
	}
	resolved, err := plugincaps.ValidateExplicit(requested, resolver)
	if err != nil {
		return nil, api.UserError{Code: "bad_plugins", Msg: err.Error(), Status: http.StatusBadRequest}
	}
	inImage := map[string]bool{}
	for _, plugin := range manifest.Plugins {
		inImage[plugin.Name] = true
	}
	for _, name := range resolved {
		if !inImage[name] {
			return nil, api.UserError{Code: "plugin_not_in_image", Msg: fmt.Sprintf("plugin %q is not in image %s; build an image with it and select it with agent image set", name, a.ImageRef), Status: http.StatusBadRequest}
		}
	}
	return resolved, nil
}

// validHarnessTypes are the harness types internal/core/harness.Get() knows about.
var validHarnessTypes = map[string]bool{
	"claude":   true,
	"codex":    true,
	"opencode": true,
	"cursor":   true,
	"stub":     true,
}

// agentHarness gets or sets the agent's harness type. Omitting `value` reads it.
// A non-empty value is validated against the known harness types and persisted;
// like interactive it changes the launch mode, so callers restart the agent to
// apply it. This handler does not restart the agent.
func agentHarness() dispatch.Command {
	return registry.WithResult[AgentHarnessResult](dispatch.Command{
		Path:    "agent.harness",
		Summary: "Get or set the agent harness type (omit value to read); restart the agent to apply",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "value", Type: registry.String, Help: "new harness type claude|codex|opencode|cursor|stub (omit to read)"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/harness"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if v := p.String("value"); v != "" {
				if !validHarnessTypes[v] {
					return nil, api.UserError{Code: "bad_value", Msg: "value must be one of claude|codex|opencode|cursor|stub"}
				}
				a.HarnessType = v
				if err := agentStore(c).Update(a); err != nil {
					return nil, err
				}
			}
			return AgentHarnessResult{Name: a.Name, Harness: a.HarnessType}, nil
		},
	})
}
