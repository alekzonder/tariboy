package modproto

// Operation is one background daemon operation: an image or workflow build.
// ImageResult or WorkflowResult holds the result of a succeeded build;
// ErrorCode and ErrorMessage explain a failed or interrupted one.
type Operation struct {
	ID             int64                     `json:"id"`
	Kind           string                    `json:"kind"`
	Title          string                    `json:"title"`
	Status         string                    `json:"status"`
	Initiator      string                    `json:"initiator"`
	Params         map[string]string         `json:"params"`
	ImageResult    *ImageBuildResult         `json:"image_result,omitempty"`
	WorkflowResult *WorkflowImageBuildResult `json:"workflow_result,omitempty"`
	ErrorCode      string                    `json:"error_code,omitempty"`
	ErrorMessage   string                    `json:"error_message,omitempty"`
	CreatedAt      string                    `json:"created_at"`
	FinishedAt     string                    `json:"finished_at,omitempty"`
}

// OperationStarted is the result of a build request: the started operation,
// or the finished one when the request asked to wait.
type OperationStarted struct {
	Operation Operation `json:"operation"`
}

// WorkflowImageBuildResult is the workflow.build result; Created is false when
// the same content was already published.
type WorkflowImageBuildResult struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Digest  string   `json:"digest"`
	Tags    []string `json:"tags"`
	Created bool     `json:"created"`
}

// ManifestRole is ROLE.md from the build context of an image or workflow
// image. It is metadata only and never part of a prompt.
type ManifestRole struct {
	Text string `json:"text"`
}

// ImageBuilt is one ref an image build published.
type ImageBuilt struct {
	Name   string `json:"name"`
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
	Layers int    `json:"layers"`
}

// ImageBuildResult is the result of image.build. A build that publishes one
// ref, or the default tags, returns that ref's keys; a build with several
// explicit tags returns only images, one entry per tag.
type ImageBuildResult struct {
	Name   string       `json:"name,omitempty"`
	Tag    string       `json:"tag,omitempty"`
	Digest string       `json:"digest,omitempty"`
	Layers *int         `json:"layers,omitempty"`
	Images []ImageBuilt `json:"images,omitempty"`
}

// OperationCreateRequest opens a workflow build for one path or source.
type OperationCreateRequest struct {
	Kind      string `json:"kind"`
	Initiator string `json:"initiator,omitempty"`
	Path      string `json:"path,omitempty"`
	Source    string `json:"source,omitempty"`
}

type OperationAppendRequest struct {
	Line string `json:"line"`
}

type OperationAppendResponse struct {
	ID int64 `json:"id"`
}

type OperationFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// OperationFinishRequest reports exactly one build outcome.
type OperationFinishRequest struct {
	WorkflowResult *WorkflowImageBuildResult `json:"workflow_result,omitempty"`
	Failure        *OperationFailure         `json:"failure,omitempty"`
}
