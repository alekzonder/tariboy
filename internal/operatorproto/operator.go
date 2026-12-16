// Package operatorproto holds command contracts shared by the daemon and CLI.
package operatorproto

import (
	"net/http"
	"strconv"

	"github.com/alekzonder/tariboy/internal/apierror"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	MaxFileUploadBytes    int64 = 1 << 30
	DefaultKeep                 = 5
	DefaultOperationsPage       = 50
	StatusSucceeded             = "succeeded"
)

func OperationID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 {
		return 0, apierror.UserError{Code: "bad_request", Msg: "operation id must be a positive number", Status: http.StatusBadRequest}
	}
	return id, nil
}

// SecretStored confirms secret.store saved an agent secret.
type SecretStored struct {
	Name   string `json:"name"`
	Key    string `json:"key"`
	Stored bool   `json:"stored"`
}

// OperationList is one page of operations, newest first.
type OperationList struct {
	Operations []modproto.Operation `json:"operations"`
	Total      int                  `json:"total"`
	Page       int                  `json:"page"`
	Limit      int                  `json:"limit"`
}

// OperationLog is the part of an operation log from Offset to Next. Size is
// the log size when it was read; Finished means the operation had ended, so
// the log grows no more. Available is false when the log file is gone.
type OperationLog struct {
	ID        int64  `json:"id"`
	Offset    int64  `json:"offset"`
	Next      int64  `json:"next"`
	Size      int64  `json:"size"`
	Content   string `json:"content"`
	Finished  bool   `json:"finished"`
	Available bool   `json:"available"`
}
