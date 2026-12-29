package core

import (
	"context"

	"github.com/alekzonder/tariboy/next/libs/harnesskit"
)

// AgentPatch keeps omitted settings. An empty capabilities list revokes all grants.
type AgentPatch struct {
	Name            string    `json:"name"`
	Image           *string   `json:"image,omitempty"`
	Harness         *string   `json:"harness,omitempty"`
	CWD             *string   `json:"cwd,omitempty"`
	Model           *string   `json:"model,omitempty"`
	Effort          *string   `json:"effort,omitempty"`
	Prompt          *string   `json:"prompt,omitempty"`
	ExecutionMode   *string   `json:"execution_mode,omitempty"`
	SessionPolicy   *string   `json:"session_policy,omitempty"`
	PermissionMode  *string   `json:"permission_mode,omitempty"`
	Interactive     *bool     `json:"interactive,omitempty"`
	IntervalSeconds *int      `json:"interval_seconds,omitempty"`
	TimeoutSeconds  *int      `json:"timeout_seconds,omitempty"`
	Capabilities    *[]string `json:"capabilities,omitempty"`
}

func setIfPresent[T any](dst *T, value *T) {
	if value != nil {
		*dst = *value
	}
}

// Patch merges and validates changes under the same lock as the write.
func (s *Agents) Patch(ctx context.Context, p AgentPatch) (updated Agent, err error) {
	ctx, end := s.r.begin(ctx, "core.agent.patch")
	defer func() { end(err) }()
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	a, err := s.getForChange(ctx, p.Name)
	if err != nil {
		return Agent{}, err
	}
	c := a.Config
	setIfPresent(&c.Image, p.Image)
	if a.Image != c.Image {
		c.Capabilities = nil
	}
	setIfPresent(&c.Harness, p.Harness)
	setIfPresent(&c.CWD, p.CWD)
	setIfPresent(&c.Model, p.Model)
	setIfPresent(&c.Effort, p.Effort)
	setIfPresent(&c.Prompt, p.Prompt)
	setIfPresent(&c.SessionPolicy, p.SessionPolicy)
	setIfPresent(&c.PermissionMode, p.PermissionMode)
	setIfPresent(&c.IntervalSeconds, p.IntervalSeconds)
	setIfPresent(&c.TimeoutSeconds, p.TimeoutSeconds)
	setIfPresent(&c.Capabilities, p.Capabilities)
	if p.ExecutionMode != nil {
		c.ExecutionMode = *p.ExecutionMode
		c.Interactive = false
	}
	if p.Interactive != nil {
		c.Interactive = *p.Interactive
		if p.ExecutionMode == nil {
			c.ExecutionMode = ""
		}
	}
	c.SetDefaults()
	if harnesskit.DescribeMode(a.ExecutionMode).Session && !harnesskit.DescribeMode(c.ExecutionMode).Session {
		if p.SessionPolicy == nil {
			c.SessionPolicy = "fresh"
		}
	}
	if err := s.validate(ctx, &c, p.PermissionMode != nil || c.Harness != a.Harness || c.ExecutionMode != a.ExecutionMode); err != nil {
		return Agent{}, err
	}
	return s.saveConfig(ctx, a, c, false)
}
