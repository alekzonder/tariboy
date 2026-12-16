// Package imageartifact transfers runnable archives to and from the core image store.
package imageartifact

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/modulecaps"
	"github.com/alekzonder/tariboy/internal/image"
)

// Service owns access to published images and their local provenance.
type Service struct {
	Images               *image.Store
	Provenance           imageprovenance.Store
	ExternalCapabilities modulecaps.ExternalResolver
}

func artifactSHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func capabilityNames(manifest image.Manifest) []string {
	names := make([]string, len(manifest.Capabilities))
	for i, capability := range manifest.Capabilities {
		names[i] = capability.Name
	}
	return names
}
