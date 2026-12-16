package commands

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agent"
	"github.com/alekzonder/tariboy/internal/core/agentdir"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/groups"
	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/loop"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func contextGet() dispatch.Command {
	return registry.WithResult[AgentContextResult](dispatch.Command{
		Path:    "context.get",
		Summary: "Read the agent's CONTEXT.md",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/context"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			l := agentdir.New(agentsDir(c), a.Name)
			data, err := os.ReadFile(l.ContextPath())
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}
			return AgentContextResult{Name: a.Name, Context: string(data)}, nil
		},
	})
}

func contextSet() dispatch.Command {
	return registry.WithResult[AgentSavedResult](dispatch.Command{
		Path:    "context.set",
		Summary: "Overwrite the agent's CONTEXT.md",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "text", Type: registry.String, Help: "new CONTEXT.md contents"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/context"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			l := agentdir.New(agentsDir(c), a.Name)
			if err := writeFileAtomic(l.ContextPath(), []byte(p.String("text"))); err != nil {
				return nil, err
			}
			return AgentSavedResult{Name: a.Name, Saved: true}, nil
		},
	})
}

// writeFileAtomic mirrors agentapi's writeContextAtomic: write to a temp file
// in the same directory, then rename over the destination so readers never
// see a partial write.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".context-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op once renamed

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func promptGet() dispatch.Command {
	return registry.WithResult[AgentPromptPreview](dispatch.Command{
		Path:    "prompt.get",
		Summary: "Preview the agent's assembled next-iteration prompt",
		Args:    []registry.Arg{{Name: "name", Type: registry.String, Required: true, Help: "agent name"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/prompt"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			a, err := getAgent(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			l := agentdir.New(agentsDir(c), a.Name)
			man, err := readManifest(filepath.Join(l.ImageDir(), "manifest.json"))
			if err != nil {
				return nil, api.UserError{Code: "not_provisioned", Msg: "agent " + a.Name + " has no provisioned image: " + err.Error()}
			}
			contextText, err := os.ReadFile(l.ContextPath())
			if err != nil && !os.IsNotExist(err) {
				return nil, err
			}

			cwd := a.Cwd
			if cwd == "" {
				cwd = l.Workdir()
			}
			var prompt string
			layers := promptLayers(man.Layers)
			texts := previewTexts{mode: modproto.ModeRequest}
			if a.ImageRef != image.BareRef.String() {
				if texts, err = previewGoal(p.Ctx, c, a); err != nil {
					return nil, err
				}
			}
			if a.ImageRef == image.BareRef.String() {
				layers = AgentPromptLayers{}
			} else if man.SchemaVersion == 2 {
				data, err := os.ReadFile(filepath.Join(l.ImageDir(), "prompt", "template.json"))
				if err != nil {
					return nil, api.UserError{Code: "not_provisioned", Msg: err.Error()}
				}
				var template image.PromptTemplate
				if err := json.Unmarshal(data, &template); err != nil {
					return nil, err
				}
				prompt, err = loop.RenderPromptTemplate(template, l.ImageDir(), loop.RuntimePromptValues{
					Identity: loop.FormatRuntimeIdentity(a.Name, a.ImageRef, man.ImageVersion, a.ImageDigest, cwd, ""), Mode: texts.mode, ModeText: texts.modeText, Goal: texts.goal, Context: string(contextText),
					Messages: "[runtime: messages]", UserPrompt: a.UserPrompt, OneShot: "[runtime: one-shot]",
				})
				if err != nil {
					return nil, err
				}
				layers = promptLayers(template.Entries)
			} else {
				imagePrompt, err := os.ReadFile(filepath.Join(l.ImageDir(), "PROMPT.md"))
				if err != nil {
					return nil, api.UserError{Code: "not_provisioned", Msg: err.Error()}
				}
				tail, _ := os.ReadFile(filepath.Join(l.ImageDir(), "PROMPT_TAIL.md"))
				prompt, err = loop.AssemblePrompt(loop.PromptParts{Agent: a.Name, Cwd: cwd, ImagePrompt: string(imagePrompt), Context: string(contextText), UserPrompt: a.UserPrompt, Mode: texts.mode, ModeText: texts.modeText, Goal: texts.goal, Messages: "[runtime: messages]", OneShot: "[runtime: one-shot]", Tail: string(tail)})
				if err != nil {
					return nil, err
				}
			}

			return AgentPromptPreview{Name: a.Name, Prompt: prompt, Layers: layers}, nil
		},
	})
}

// promptLayers copies items into prompt layers; nil stays nil, so it still
// encodes as null.
func promptLayers[T any](items []T) AgentPromptLayers {
	if items == nil {
		return nil
	}
	layers := make(AgentPromptLayers, 0, len(items))
	for _, item := range items {
		layers = append(layers, item)
	}
	return layers
}

func readManifest(path string) (image.Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return image.Manifest{}, err
	}
	var man image.Manifest
	if err := json.Unmarshal(data, &man); err != nil {
		return image.Manifest{}, err
	}
	return man, nil
}

// previewTexts are the mode line and Goal texts of a preview: the mode's
// name, slot "mode" and slot "goal"; empty texts are the core's defaults.
type previewTexts struct {
	mode, modeText, goal string
}

// previewGoal asks iteration.prepare for a dry run of the agent's next
// iteration: the mode and the Goal text it would get, with nothing written.
// Without a provider of the hook the iteration is a request iteration with
// the core's texts.
func previewGoal(ctx context.Context, c *dispatch.Ctx, a agent.Agent) (previewTexts, error) {
	request := previewTexts{mode: modproto.ModeRequest}
	if c.PrepareIteration == nil {
		return request, nil
	}
	view := a.ModuleView()
	view.Group = groups.Membership(groups.OptionalSnapshot(ctx, c.GroupServices), view.Name, view.Incarnation).Name
	resp, handled, err := c.PrepareIteration(ctx, modproto.IterationPrepareRequest{
		Agent: a.Name, At: time.Now().UTC(), DryRun: true, AgentConfig: view,
	})
	if err != nil {
		return previewTexts{}, err
	}
	if !handled {
		return request, nil
	}
	if err := loop.CheckIterationMode(resp.Focus.Mode); err != nil {
		return previewTexts{}, err
	}
	return previewTexts{mode: resp.Focus.Mode, modeText: resp.Slots[modproto.SlotMode], goal: resp.Slots[modproto.SlotGoal]}, nil
}
