package commands

import modproto "github.com/alekzonder/tariboy/sdk/protocol"

type Operation = modproto.Operation
type OperationStarted = modproto.OperationStarted

// OperationList is one page of operations, newest first.
type OperationList struct {
	Operations []Operation `json:"operations"`
	Total      int         `json:"total"`
	Page       int         `json:"page"`
	Limit      int         `json:"limit"`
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
