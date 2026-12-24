package rpckit

import (
	"context"
	"regexp"
)

// IncompatibleAPI means a versioned call failed before dispatch to a provider.
const IncompatibleAPI = -32005

type versionKey struct{}

// WithAPIVersion sets the required API version on a single JSON-RPC call.
func WithAPIVersion(ctx context.Context, version string) context.Context {
	return context.WithValue(ctx, versionKey{}, version)
}

// APIVersion returns the caller's requirement, or "" for legacy calls.
func APIVersion(ctx context.Context) string {
	v, _ := ctx.Value(versionKey{}).(string)
	return v
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func ValidAPIVersion(version string) bool { return versionPattern.MatchString(version) }

// CompatibleAPI requires the same major and at least the requested minor.
func CompatibleAPI(actual, required string) bool {
	a, b := versionPattern.FindStringSubmatch(actual), versionPattern.FindStringSubmatch(required)
	if a == nil || b == nil || a[1] != b[1] {
		return false
	}
	if len(a[2]) != len(b[2]) {
		return len(a[2]) > len(b[2])
	}
	return a[2] >= b[2]
}
