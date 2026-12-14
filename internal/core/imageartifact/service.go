// Package imageartifact transfers runnable archives to and from the core image store.
package imageartifact

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/alekzonder/tariboy/internal/core/image"
	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/plugincaps"
)

// Service owns access to published images and their local provenance.
type Service struct {
	Images          *image.Store
	Provenance      imageprovenance.Store
	ExternalPlugins plugincaps.ExternalResolver
}

func artifactSHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func pluginNames(manifest image.Manifest) []string {
	names := make([]string, len(manifest.Plugins))
	for i, plugin := range manifest.Plugins {
		names[i] = plugin.Name
	}
	return names
}
