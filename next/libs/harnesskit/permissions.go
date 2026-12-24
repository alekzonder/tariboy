package harnesskit

import (
	"fmt"
	"slices"
	"strings"
)

// PermissionMode is a public policy, never a native harness mode.
type PermissionMode string

const (
	Thread = "thread"
	Agent  = "agent"
)

func (c Config) subject() string {
	if c.Iteration || !DescribeMode(c.Mode).Session {
		return Agent
	}
	return Thread
}

// ResolvePermission selects a creation default only when requested is empty.
func ResolvePermission(subject, requested string, caps Capabilities) (PermissionMode, error) {
	if subject != Thread && subject != Agent {
		return "", ErrInvalid
	}
	values := caps.Fields["permission_mode"].Values
	if subject == Agent && DescribeMode(caps.Mode).Session && slices.Contains(values, "ask") {
		values = slices.DeleteFunc(slices.Clone(values), func(v string) bool { return v == "ask" })
	}
	if requested == "" {
		requested = "ask"
		if subject == Agent {
			requested = "auto-review"
			if !slices.Contains(values, requested) && slices.Contains(values, "deny") {
				requested = "deny"
			}
		}
	}
	if !slices.Contains(values, requested) {
		return "", fmt.Errorf("%w: permission_mode %q for %s %s, choose one of [%s]", ErrUnsupported, requested, caps.Harness, caps.Mode, strings.Join(values, ", "))
	}
	return PermissionMode(requested), nil
}

func (c Config) permissionCatalog(caps *Capabilities, verified bool) {
	values := []string{"default"}
	if verified {
		ask := c.subject() == Thread || caps.Mode == "tmux"
		switch caps.Harness {
		case "codex":
			values = append(values, "read-only", "auto-review", "deny", "full-access")
		case "claude":
			values = append(values, "accept-edits", "deny", "full-access")
		}
		if ask && (caps.Harness == "codex" || caps.Harness == "claude") {
			values = append(values, "ask")
		}
	}
	field := Field{Type: "string", Support: Supported, Values: values}
	caps.Fields["permission_mode"] = field
	mode, _ := ResolvePermission(c.subject(), "", *caps)
	field.Default = string(mode)
	caps.Fields["permission_mode"] = field
}

func (c Config) checkPermissions(caps *Capabilities) error {
	verified := caps.Version == verifiedVersion[c.Harness] || c.Harness == "codex" && caps.Version == "0.179.0"
	c.permissionCatalog(caps, verified)
	if c.PermissionMode == "" {
		return nil
	}
	_, err := ResolvePermission(c.subject(), c.PermissionMode, *caps)
	return err
}
