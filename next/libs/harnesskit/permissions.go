package harnesskit

import (
	"context"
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

// PermissionError contains only catalog choices and public policy names.
type PermissionError struct {
	cause   error
	message string
}

func (e *PermissionError) Error() string { return e.message }
func (e *PermissionError) Unwrap() error { return e.cause }

func permissionError(cause error, requested string, caps Capabilities, choices []string) error {
	switch requested {
	case "default", "read-only", "ask", "accept-edits", "auto-review", "deny", "full-access", "yolo", "approve-for-me", "never", "on-request", "untrusted", "on-failure", "plan", "acceptEdits", "dontAsk":
	default:
		requested = "<invalid>"
	}
	detail := "choose one of [" + strings.Join(choices, ", ") + "]"
	if cause == ErrInvalid {
		detail = "remove the conflicting sandbox option or select default"
	}
	return &PermissionError{cause, fmt.Sprintf("Unsupported permission_mode %q for %s %s, %s", requested, caps.Harness, caps.Mode, detail)}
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
		return "", permissionError(ErrUnsupported, requested, caps, values)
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

// PermissionCatalog verifies the executable on the launch PATH without starting
// a conversation. Missing or unverifiable programs allow only native defaults.
func (c Config) PermissionCatalog(ctx context.Context) (Capabilities, error) {
	caps, err := c.Catalog()
	if err != nil || len(caps.Fields["permission_mode"].Values) == 1 {
		return caps, err
	}
	bin, err := c.Executable()
	if err == nil {
		version, _ := c.probeVersion(ctx, bin)
		if c.verifiedPermissions(version) {
			caps.Version = version
		}
	}
	c.permissionCatalog(&caps, caps.Version != "")
	return caps, ctx.Err()
}

func (c Config) verifiedPermissions(version string) bool {
	return version != "" && (version == verifiedVersion[c.Harness] || c.Harness == "codex" && version == "0.179.0")
}

func (c Config) checkPermissions(caps *Capabilities) error {
	c.permissionCatalog(caps, c.verifiedPermissions(caps.Version))
	if c.PermissionMode == "" {
		return nil
	}
	_, err := ResolvePermission(c.subject(), c.PermissionMode, *caps)
	return err
}
