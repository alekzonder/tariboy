package modproto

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
