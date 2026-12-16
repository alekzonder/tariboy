package protocol

import (
	"errors"
	"strings"
)

// ImageExportRequest selects the image to capture.
type ImageExportRequest struct {
	Ref string `json:"ref"`
}

// ImageValidationResult confirms successful validation without installing.
type ImageValidationResult struct {
	Valid bool `json:"valid"`
}

// ImageArtifact describes one runnable image archive sent as a separate stream.
// Digest identifies the image, while SHA256 and Size describe the compressed bytes.
type ImageArtifact struct {
	Ref          string   `json:"ref"`
	Digest       string   `json:"digest"`
	SHA256       string   `json:"sha256"`
	Size         int64    `json:"size"`
	Capabilities []string `json:"capabilities"`
}

// ImageInstallResult identifies the published image at its destination.
type ImageInstallResult struct {
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
	Reused bool   `json:"reused"`
}

func (r *ImageExportRequest) UnmarshalJSON(data []byte) error {
	type request ImageExportRequest
	var v request
	if !ValidUnicodeJSON(data) || decodeProjectionFields(data, &v, "ref") != nil || strings.TrimSpace(v.Ref) == "" {
		return errors.New("invalid image export request")
	}
	*r = ImageExportRequest(v)
	return nil
}

func (r *ImageValidationResult) UnmarshalJSON(data []byte) error {
	type result ImageValidationResult
	var v result
	if decodeProjectionFields(data, &v, "valid") != nil || !v.Valid {
		return errors.New("invalid image validation result")
	}
	*r = ImageValidationResult(v)
	return nil
}

func (r *ImageInstallResult) UnmarshalJSON(data []byte) error {
	type result ImageInstallResult
	var v result
	if !ValidUnicodeJSON(data) || decodeProjectionFields(data, &v, "ref", "digest", "reused") != nil ||
		strings.TrimSpace(v.Ref) == "" || strings.TrimSpace(v.Digest) == "" {
		return errors.New("invalid image install result")
	}
	*r = ImageInstallResult(v)
	return nil
}
