package modproto

// ImageArtifact describes one runnable image archive sent as a separate stream.
// Digest identifies the image, while SHA256 and Size describe the compressed bytes.
type ImageArtifact struct {
	Ref     string   `json:"ref"`
	Digest  string   `json:"digest"`
	SHA256  string   `json:"sha256"`
	Size    int64    `json:"size"`
	Plugins []string `json:"plugins"`
}

// ImageInstallResult identifies the published image at its destination.
type ImageInstallResult struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
	Reused bool   `json:"reused"`
}
