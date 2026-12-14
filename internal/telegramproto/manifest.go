// Package telegramproto shares the bundled Telegram declaration between the
// host and the executable without either importing the other's implementation.
package telegramproto

import (
	"bytes"
	_ "embed"
	"encoding/json"
)

//go:embed manifest.json
var manifest []byte

// ManifestJSON fills in the build version for the manifest command and host.
func ManifestJSON(version string) []byte {
	quoted, _ := json.Marshal(version)
	return bytes.Replace(manifest, []byte(`"$version"`), quoted, 1)
}
