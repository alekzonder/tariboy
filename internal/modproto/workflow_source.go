package modproto

type WorkflowSourceRequest struct {
	Selector string `json:"selector"`
}
type WorkflowSourceResponse struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type WorkflowSourceCheckRequest struct{}
type WorkflowSourceCheckResponse struct {
	ID string `json:"id"`
}
