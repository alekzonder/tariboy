package modproto

import (
	"encoding/json"
	"errors"
)

type IterationImagesRequest struct {
	IDs []string `json:"ids"`
}

type IterationImagesResponse struct {
	Rows []IterationImage `json:"rows"`
}

type IterationImage struct {
	ID           string `json:"id"`
	Agent        string `json:"agent"`
	ImageRef     string `json:"image_ref"`
	ImageVersion string `json:"image_version"`
	ImageDigest  string `json:"image_digest"`
}

// AIUsageByIterationRequest selects a request period [Since, Until) or
// lifetime usage for TaskKeys.
type AIUsageByIterationRequest struct {
	Since                   string   `json:"since,omitempty"`
	Until                   string   `json:"until,omitempty"`
	TaskKeys                []string `json:"task_keys,omitempty"`
	IncludeFallbackVersions bool     `json:"include_fallback_versions,omitempty"`
}

type AIUsageByIterationResponse struct {
	Rows             []AIUsageByIterationRow `json:"rows"`
	FallbackVersions map[string]string       `json:"fallback_versions,omitzero"`
}

// AIUsageByIterationRow keeps the unrounded cost and the original image
// version. The caller chooses which snapshot supplies missing versions.
type AIUsageByIterationRow struct {
	Iteration        string  `json:"iteration"`
	Agent            string  `json:"agent"`
	TaskKey          string  `json:"task_key"`
	StartedAt        string  `json:"started_at"`
	InputTokens      int64   `json:"input_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	ImageRef         string  `json:"image_ref"`
	ImageVersion     string  `json:"image_version"`
	ImageDigest      string  `json:"image_digest"`
}

// Require every listed field, including empty arrays and zero counters.
func decodeIterationFields(data []byte, out any, keys ...string) error {
	if len(ExactJSONFields(data, keys...)) != len(keys) {
		return errors.New("invalid iteration projection fields")
	}
	return json.Unmarshal(data, out)
}

func (r *IterationImagesResponse) UnmarshalJSON(data []byte) error {
	type response IterationImagesResponse
	return decodeIterationFields(data, (*response)(r), "rows")
}

func (r *AIUsageByIterationResponse) UnmarshalJSON(data []byte) error {
	// Only the caller knows whether fallback_versions was requested.
	fields := ExactJSONFields(data, "rows", "fallback_versions")
	if fields["rows"] == nil {
		return errors.New("invalid iteration projection fields")
	}
	type response AIUsageByIterationResponse
	return json.Unmarshal(data, (*response)(r))
}

func (r *IterationImage) UnmarshalJSON(data []byte) error {
	type row IterationImage
	return decodeIterationFields(data, (*row)(r), "id", "agent", "image_ref", "image_version", "image_digest")
}

func (r *AIUsageByIterationRow) UnmarshalJSON(data []byte) error {
	type row AIUsageByIterationRow
	return decodeIterationFields(data, (*row)(r), "iteration", "agent", "task_key", "started_at",
		"input_tokens", "output_tokens", "cache_write_tokens", "cache_read_tokens",
		"cost_usd", "image_ref", "image_version", "image_digest")
}
