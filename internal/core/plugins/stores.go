package plugins

import (
	_ "embed"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

//go:embed stores-manifest.json
var storesManifest []byte

// StoresManifest supplies the host declaration independently of the installed sibling.
func StoresManifest(version string) (Manifest, error) {
	m, err := ParseManifest(storesManifest)
	m.Version = version
	return m, err
}

// StoresOperatorDeadlines returns fresh host rules for verified Stores.
func StoresOperatorDeadlines() map[string]modproto.OperatorDeadline {
	return map[string]modproto.OperatorDeadline{
		"POST /api/stores":                   modproto.DeadlineCaller,
		"GET /api/stores":                    modproto.DeadlineCaller,
		"GET /api/stores/{name}":             modproto.DeadlineCaller,
		"POST /api/stores/{name}/refresh":    modproto.DeadlineCaller,
		"POST /api/stores/{name}/auto":       modproto.DeadlineCaller,
		"POST /api/stores/{name}/ref":        modproto.DeadlineCaller,
		"DELETE /api/stores/{name}":          modproto.DeadlineCaller,
		"GET /api/images/{ref}/export":       modproto.DeadlineCaller,
		"POST /api/image-imports":            modproto.DeadlineCaller,
		"POST /api/image-imports/{id}/apply": modproto.DeadlineCaller,
	}
}
