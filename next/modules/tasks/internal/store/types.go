package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var (
	ErrUnknownAgent  = errors.New("unknown agent")
	ErrNotFound      = errors.New("not_found")
	ErrQueueNotFound = fmt.Errorf("queue: %w", ErrNotFound)
	ErrForbidden     = errors.New("forbidden")
	ErrConflict      = errors.New("conflict")
)

type Store struct {
	DB *sql.DB
	// Resolve returns ErrUnknownAgent only for a confirmed absent name.
	Resolve func(context.Context, string) (string, error)
}

// Actor comes exclusively from the host. A name alone grants no rights.
type Actor struct {
	Name, Instance string
	Operator       bool
}

// Input uses Agent for assign and individual add/remove operations,
// Assignee for create and list. Version is required for task field edits.
type Input struct {
	WaitingFor  string  `json:"waiting_for,omitempty"`
	ReplyMode   string  `json:"reply_mode,omitempty"`
	Key         string  `json:"key"`
	Queue       string  `json:"queue"`
	Title       string  `json:"title"`
	Description *string `json:"description"`
	Status      string  `json:"status"`
	Parent      string  `json:"parent"`
	Priority    string  `json:"priority"`
	Importance  *int64  `json:"importance"`
	Assignee    string  `json:"assignee"`
	Agent       string  `json:"agent"`
	Operation   string  `json:"operation"`
	Text        string  `json:"text"`
	RequestID   string  `json:"request_id"`
	Version     int64   `json:"version"`
	Limit       int     `json:"limit"`
	Offset      int     `json:"offset"`
}

type Queue struct {
	ReplyMode string   `json:"reply_mode" db:"reply_mode"`
	Prefix    string   `json:"prefix"`
	Model     string   `json:"model"`
	Owners    []string `json:"owners" db:"-"`
}

type Task struct {
	WaitingFor    []string       `json:"waiting_for" db:"-"`
	ReplyRequests []ReplyRequest `json:"reply_requests" db:"-"`
	Instance      string         `json:"-"`
	ID            int64          `json:"id"`
	Key           string         `json:"key"`
	Queue         string         `json:"queue"`
	Parent        string         `json:"parent"`
	Title         string         `json:"title"`
	Description   string         `json:"description"`
	Assignee      string         `json:"assignee"`
	Author        string         `json:"author"`
	Access        []string       `json:"access" db:"-"`
	Status        string         `json:"status"`
	Category      string         `json:"category"`
	Level         string         `json:"level"`
	Priority      string         `json:"priority"`
	Importance    int64          `json:"importance"`
	Version       int64          `json:"version"`
	Created       string         `json:"created"`
	Updated       string         `json:"updated"`
}

type ReplyRequest struct {
	Recipient string `json:"recipient"`
	CommentID int64  `json:"comment_id" db:"comment_id"`
	Created   string `json:"created"`
}

type Comment struct {
	ID         int64    `json:"id"`
	Key        string   `json:"key"`
	Text       string   `json:"text"`
	Author     string   `json:"author"`
	Created    string   `json:"created"`
	Unresolved []string `json:"unresolved,omitempty" db:"-"`
}

// Delivery is keyed by a durable Mail/event ID. Empty Name on a mention means customer.
type Delivery struct {
	ID, Kind, Name, Instance, Key, Subject, Text string
}
