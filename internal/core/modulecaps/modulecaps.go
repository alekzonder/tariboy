// Package modulecaps declares built-in capability metadata.
package modulecaps

import (
	"fmt"

	"github.com/alekzonder/tariboy/internal/imagecontract"
)

var (
	CORE = []string{"whoami", "loop", "mail"}
	// OPTIONAL contains built-in capabilities selectable in an image. External
	// capabilities are accepted only through a resolver for installed manifests.
	// messages is the old name of mail, still accepted from older images.
	OPTIONAL = []string{"context", "status", "schedule", "scripts", "goal", "image-creator", "tasks", "assessments", "messages"}
	// INSTRUCTION_ONLY contains schema-v2 built-ins that contribute no route,
	// command, or shim.
	INSTRUCTION_ONLY = []string{"workdir"}
)

// ResolvedCapability is the capability information resolved for an installed
// external capability.
type ResolvedCapability = imagecontract.ResolvedCapability
type ExternalResolver = imagecontract.ExternalResolver

func known(name string) bool {
	for _, n := range CORE {
		if n == name {
			return true
		}
	}
	return IsOptional(name)
}

func IsOptional(name string) bool {
	for _, n := range OPTIONAL {
		if n == name {
			return true
		}
	}
	return false
}

// ResolveWithExternal returns the core capabilities followed by requested ones,
// the capability union already-built schema-v1 manifests run with.
func ResolveWithExternal(requested []string, resolver ExternalResolver) ([]string, error) {
	out := make([]string, 0, len(CORE)+len(requested))
	seen := map[string]bool{}
	for _, n := range CORE {
		out = append(out, n)
		seen[n] = true
	}
	for _, n := range requested {
		if !known(n) {
			if resolver == nil {
				return nil, fmt.Errorf("unknown capability %q", n)
			}
			external, err := resolver(n)
			if err != nil {
				return nil, err
			}
			if !external.Installed {
				return nil, fmt.Errorf("unknown capability %q", n)
			}
		}
		if !seen[n] {
			out = append(out, n)
			seen[n] = true
		}
	}
	return out, nil
}

// ValidateExplicit validates schema-v2 capabilities without adding or reordering.
func ValidateExplicit(requested []string, resolver ExternalResolver) ([]string, error) {
	out := make([]string, 0, len(requested))
	seen := map[string]bool{}
	for _, name := range requested {
		if seen[name] {
			return nil, fmt.Errorf("duplicate capability %q", name)
		}
		seen[name] = true
		if err := imagecontract.ValidateCapability(name, resolver); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, nil
}
