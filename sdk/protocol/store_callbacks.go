package protocol

import (
	"errors"
	"strings"
)

// AgentImageBuildRequest builds from the calling agent's workspace.
// An explicit empty tag asks the builder to choose the default tags.
type AgentImageBuildRequest struct {
	Agent string `json:"agent"`
	Name  string `json:"name"`
	Tag   string `json:"tag"`
	Path  string `json:"path"`
}

// AgentImageBuildResult reports all published tags, with Tag first.
type AgentImageBuildResult struct {
	Name   string   `json:"name"`
	Tag    string   `json:"tag"`
	Tags   []string `json:"tags"`
	Digest string   `json:"digest"`
	Layers int      `json:"layers"`
}

// AutoImageBuildRequest selects one Store image for automatic build.
type AutoImageBuildRequest struct {
	Selector string `json:"selector"`
}

// StoreRemovedRequest reports the registration removed from the catalog.
type StoreRemovedRequest struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// StoreCallbackResult acknowledges an automatic build or removal notification.
type StoreCallbackResult struct {
	Completed bool `json:"completed"`
}

func (r *AgentImageBuildRequest) UnmarshalJSON(data []byte) error {
	type request AgentImageBuildRequest
	var v request
	// The handler reports the tool's missing_args error for an empty name or path.
	if !ValidUnicodeJSON(data) || decodeProjectionFields(data, &v, "agent", "name", "tag", "path") != nil ||
		strings.TrimSpace(v.Agent) == "" {
		return errors.New("invalid agent image build request")
	}
	*r = AgentImageBuildRequest(v)
	return nil
}

func (r *AgentImageBuildResult) UnmarshalJSON(data []byte) error {
	type result AgentImageBuildResult
	var v result
	if !ValidUnicodeJSON(data) || decodeProjectionFields(data, &v, "name", "tag", "tags", "digest", "layers") != nil ||
		strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.Digest) == "" || v.Layers < 0 ||
		len(v.Tags) == 0 || v.Tag != v.Tags[0] {
		return errors.New("invalid agent image build result")
	}
	for _, tag := range v.Tags {
		if strings.TrimSpace(tag) == "" {
			return errors.New("invalid image build tag")
		}
	}
	*r = AgentImageBuildResult(v)
	return nil
}

func (r *AutoImageBuildRequest) UnmarshalJSON(data []byte) error {
	type request AutoImageBuildRequest
	var v request
	if !ValidUnicodeJSON(data) || decodeProjectionFields(data, &v, "selector") != nil || strings.TrimSpace(v.Selector) == "" {
		return errors.New("invalid automatic image build request")
	}
	*r = AutoImageBuildRequest(v)
	return nil
}

func (r *StoreRemovedRequest) UnmarshalJSON(data []byte) error {
	type request StoreRemovedRequest
	var v request
	if !ValidUnicodeJSON(data) || decodeProjectionFields(data, &v, "name", "source") != nil ||
		strings.TrimSpace(v.Name) == "" || strings.TrimSpace(v.Source) == "" {
		return errors.New("invalid store removal request")
	}
	*r = StoreRemovedRequest(v)
	return nil
}

func (r *StoreCallbackResult) UnmarshalJSON(data []byte) error {
	type result StoreCallbackResult
	var v result
	if decodeProjectionFields(data, &v, "completed") != nil || !v.Completed {
		return errors.New("invalid store callback result")
	}
	*r = StoreCallbackResult(v)
	return nil
}
