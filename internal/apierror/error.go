package apierror

// UserError is a handler error surfaced to the caller with a JSON error
// envelope. It defaults to HTTP 400; set Status to override (e.g. 403/404) when
// a handler needs a code-specific status.
type UserError struct {
	Code   string
	Msg    string
	Status int // 0 => 400 Bad Request
	Data   map[string]any
}

func (e UserError) Error() string { return e.Code + ": " + e.Msg }
