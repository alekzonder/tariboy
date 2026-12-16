package plugins

import (
	_ "embed"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

//go:embed compose-manifest.json
var composeManifest []byte

// ComposeManifest pins the shipped program's declaration to the host version.
func ComposeManifest(version string) (Manifest, error) {
	m, err := ParseManifest(composeManifest)
	m.Version = version
	return m, err
}

// ComposeOperatorDeadlines lets team transfers use the caller's deadline.
func ComposeOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"GET /api/groups/{name}/compose":      modproto.DeadlineCaller,
		"GET /api/groups/{name}/export":       modproto.DeadlineCaller,
		"POST /api/team-imports":              modproto.DeadlineCaller,
		"POST /api/team-imports/preview-yaml": modproto.DeadlineCaller,
		"GET /api/team-imports/{id}/plan":     modproto.DeadlineCaller,
		"POST /api/team-imports/{id}/apply":   modproto.DeadlineCaller,
		"GET /api/team-imports/{id}":          modproto.DeadlineCaller,
	}
}
