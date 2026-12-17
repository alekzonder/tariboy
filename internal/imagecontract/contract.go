// Package imagecontract owns the daemon capabilities an image may declare.
package imagecontract

import "fmt"

type ResolvedCapability struct {
	Installed bool
	Prompt    string
	HasPrompt bool
}

type ExternalResolver func(name string) (ResolvedCapability, error)

// ModuleCapabilityRoutes maps a capability that a core module provides to the
// agent tools path prefix it owns. The gateway uses it only to answer for a
// module that is not running.
var ModuleCapabilityRoutes = map[string]string{
	"scripts":       "/tools/script/",
	"image-creator": "/tools/image/",
	"tasks":         "/tools/tasks/",
	"goal":          "/tools/goal/",
	"assessments":   "/tools/assessment/",
}

// ModuleOfCapability names the core module that provides capability, a key
// of ModuleCapabilityRoutes.
func ModuleOfCapability(capability string) string {
	switch capability {
	case "goal":
		return "tasks"
	case "image-creator":
		return "stores"
	default:
		return capability
	}
}

type Capability struct {
	Capability string
	Skill      string
	Launcher   string
}

type Skill struct {
	Name        string
	Executables map[string]bool
}

type Input struct {
	Capabilities []string
	Runtimes     []string
	Skills       []Skill
}

var builtins = map[string]Capability{
	"whoami": {Capability: "whoami", Skill: "whoami"},
	"loop":   {Capability: "loop", Skill: "loop", Launcher: "scripts/loop.sh"},
	"mail":   {Capability: "mail", Skill: "mail"},
	// messages is the name of mail before the mailbox; images built before it
	// keep provisioning with their messages skill.
	"messages":      {Capability: "messages", Skill: "messages"},
	"context":       {Capability: "context", Skill: "context"},
	"status":        {Capability: "status", Skill: "status"},
	"schedule":      {Capability: "schedule", Skill: "schedule"},
	"scripts":       {Capability: "scripts", Skill: "scripts"},
	"goal":          {Capability: "goal", Skill: "goal"},
	"image-creator": {Capability: "image-creator", Skill: "image-creator"},
	"tasks":         {Capability: "tasks", Skill: "tasks", Launcher: "scripts/tasks.sh"},
	"workdir":       {Capability: "workdir", Skill: "workdir"},
	// assessments opens the assessment write route; the image's own skills
	// say how to assess, so it needs no packaged skill.
	"assessments": {Capability: "assessments"},
}

var runtimes = map[string]Capability{
	"identity":         {Capability: "whoami", Skill: "whoami"},
	"goal":             {Capability: "goal", Skill: "goal"},
	"workdir":          {Capability: "workdir", Skill: "workdir"},
	"context":          {Capability: "context", Skill: "context"},
	"messages":         {Capability: "mail", Skill: "mail"},
	"awaiting-replies": {Capability: "mail", Skill: "mail"},
	"user-prompt":      {},
	"one-shot":         {},
}

func Builtin(name string) (Capability, bool) {
	capability, ok := builtins[name]
	return capability, ok
}

func Runtime(name string) (Capability, bool) {
	capability, ok := runtimes[name]
	return capability, ok
}

// HasCapability reports whether capabilities holds name, or holds messages when name is
// mail: an image built before the mailbox lists messages.
func HasCapability(capabilities map[string]bool, name string) bool {
	return capabilities[name] || (name == "mail" && capabilities["messages"])
}

// ValidateCapability accepts built-ins and names confirmed by the caller's resolver.
func ValidateCapability(name string, resolver ExternalResolver) error {
	if _, ok := Builtin(name); ok {
		return nil
	}
	if resolver == nil {
		return fmt.Errorf("unknown capability %q", name)
	}
	resolved, err := resolver(name)
	if err != nil {
		return err
	}
	if !resolved.Installed {
		return fmt.Errorf("unknown capability %q", name)
	}
	return nil
}

func Validate(input Input, resolver ExternalResolver) error {
	capabilities := make(map[string]bool, len(input.Capabilities))
	for _, name := range input.Capabilities {
		if capabilities[name] {
			return fmt.Errorf("duplicate capability %q", name)
		}
		capabilities[name] = true
		if err := ValidateCapability(name, resolver); err != nil {
			return err
		}
	}
	for _, name := range input.Runtimes {
		capability, ok := Runtime(name)
		if !ok {
			return fmt.Errorf("unknown runtime placeholder %q", name)
		}
		if capability.Capability != "" && !HasCapability(capabilities, capability.Capability) {
			return fmt.Errorf("runtime placeholder %q requires capability %q", name, capability.Capability)
		}
	}
	skills := make(map[string]Skill, len(input.Skills))
	for _, skill := range input.Skills {
		skills[skill.Name] = skill
	}
	for _, name := range input.Capabilities {
		capability, builtin := Builtin(name)
		if !builtin || capability.Skill == "" {
			continue
		}
		skill, ok := skills[capability.Skill]
		if !ok {
			return fmt.Errorf("capability %q requires packaged skill %q", name, capability.Skill)
		}
		if capability.Launcher != "" && !skill.Executables[capability.Launcher] {
			return fmt.Errorf("capability %q requires executable launcher %q", name, capability.Launcher)
		}
	}
	return nil
}
