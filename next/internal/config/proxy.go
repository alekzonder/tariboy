package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/alekzonder/tariboy/next/libs/aiproxy"
	"github.com/alekzonder/tariboy/next/libs/diagnostickit"
)

// CheckProxy runs before stopping an old daemon and before the first migration.
// Earlier shims cannot hand back a listener or switch a running CLI to a lease.
func (c Config) CheckProxy() error {
	if err := c.Proxy.CheckStartup(); err != nil {
		return err
	}
	ready, err := aiproxy.HasRoutes(filepath.Join(c.BaseDir, "aiproxy"))
	if err != nil || ready {
		return err
	}
	root, err := os.OpenRoot(c.BaseDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	for _, pattern := range []string{"sessions/*/shim.lock", "agents/*/iterations/*/shim.lock"} {
		files, err := fs.Glob(root.FS(), pattern)
		if err != nil {
			return err
		}
		for _, name := range files {
			f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return diagnostickit.New("proxy.upgrade", "Finish active iterations and unload standalone threads before upgrading the AI proxy")
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Settings omits retired startup options and distinguishes automatic pricing from fixed zero rates.
func (p Proxy) Settings() map[string]any {
	settings := map[string]any{
		"transcript_bodies": p.TranscriptBodies,
		"listen":            p.Listen, "openai_url": p.OpenAIURL, "anthropic_url": p.AnthropicURL,
		"agent_budget": p.AgentBudget, "iteration_budget": p.IterationBudget,
	}
	if p.ExplicitRates {
		settings["input_per_million"], settings["output_per_million"] = p.InputPerMillion, p.OutputPerMillion
	}
	return settings
}
