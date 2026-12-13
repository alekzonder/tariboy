package modproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// Service body limits in bytes, including the response envelope.
const (
	MaxServiceRequestBody  = 16 << 20
	MaxServiceResponseBody = 64 << 20
	MaxServiceErrorBody    = 64 << 10
)

// ServiceError is a public error from a module service call.
type ServiceError struct {
	Status int
	Code   string
	Msg    string
	Data   map[string]any
}

func (e *ServiceError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return e.Code
}

// PublicError returns the fields the daemon publishes in its error envelope.
func (e *ServiceError) PublicError() (int, string, string, map[string]any) {
	return e.Status, e.Code, e.Msg, e.Data
}

// ModuleUnavailable returns the public error for a module that cannot serve a call.
func ModuleUnavailable(module string) *ServiceError {
	return &ServiceError{
		Status: http.StatusServiceUnavailable,
		Code:   CodeModuleUnavailable,
		Msg:    "module " + module + " is unavailable",
	}
}

// IsModuleUnavailable reports whether err is a service's 503 module_unavailable.
func IsModuleUnavailable(err error) bool {
	var serviceErr *ServiceError
	return errors.As(err, &serviceErr) && serviceErr != nil &&
		serviceErr.Status == http.StatusServiceUnavailable && serviceErr.Code == CodeModuleUnavailable
}

type serviceEnvelope struct {
	OK     *bool           `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

// DecodeServiceResult checks a service success envelope and decodes its result.
func DecodeServiceResult(raw []byte, out any) error {
	var env serviceEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.OK == nil || !*env.OK ||
		len(env.Result) == 0 || bytes.Equal(env.Result, []byte("null")) || len(env.Error) != 0 {
		return errors.New("invalid service success envelope")
	}
	if err := json.Unmarshal(env.Result, out); err != nil {
		return fmt.Errorf("invalid service result: %v", err)
	}
	return nil
}

// DecodeServiceError returns a typed service error only for a valid error envelope.
func DecodeServiceError(raw []byte, status int) error {
	// A duplicate ok or code must never authorize the report's outage fallback.
	if !json.Valid(raw) {
		return errors.New("invalid service error envelope")
	}
	env := ExactJSONFields(raw, "ok", "error")
	if string(env["ok"]) != "false" || env["error"] == nil {
		return errors.New("invalid service error envelope")
	}
	body := ExactJSONFields(env["error"], "code", "message", "details")
	result := &ServiceError{Status: status}
	if json.Unmarshal(body["code"], &result.Code) != nil || result.Code == "" ||
		json.Unmarshal(body["message"], &result.Msg) != nil {
		return errors.New("invalid service error body")
	}
	if details := body["details"]; details != nil {
		dec := json.NewDecoder(bytes.NewReader(details))
		dec.UseNumber()
		if err := dec.Decode(&result.Data); err != nil {
			return errors.New("invalid service error details")
		}
	}
	return result
}
