package modproto

import (
	"errors"
	"net/http"
)

// ServiceError is a public error from a core-to-module service call.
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
