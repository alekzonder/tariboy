// Package workflowfile edits Workflowfile.yaml versions and preserves the
// original API for callers of the shared parser.
package workflowfile

import shared "github.com/alekzonder/tariboy/internal/workflowproto/workflowfile"

const (
	DefaultFilename = shared.DefaultFilename
	OwnerPool       = shared.OwnerPool
	OwnerCustomer   = shared.OwnerCustomer
	OwnerScript     = shared.OwnerScript
	RunAsQueue      = shared.RunAsQueue
	RunAsAgent      = shared.RunAsAgent

	DefaultCheckTimeout = shared.DefaultCheckTimeout
	MaxCheckTimeout     = shared.MaxCheckTimeout
	DefaultWatchTimeout = shared.DefaultWatchTimeout
	MaxWatchTimeout     = shared.MaxWatchTimeout
	MinWatchEvery       = shared.MinWatchEvery
	MinSourceEvery      = shared.MinSourceEvery
	DefaultWatchSpacing = shared.DefaultWatchSpacing
	MinWatchSpacing     = shared.MinWatchSpacing
	MaxWatchSpacing     = shared.MaxWatchSpacing
	MaxDescriptionRunes = shared.MaxDescriptionRunes
)

type (
	File            = shared.File
	Limits          = shared.Limits
	Artifact        = shared.Artifact
	Owner           = shared.Owner
	Status          = shared.Status
	Watch           = shared.Watch
	Source          = shared.Source
	Transition      = shared.Transition
	Check           = shared.Check
	EffectiveLimits = shared.EffectiveLimits
	ValidationError = shared.ValidationError
)

func Parse(path string) (*File, error)   { return shared.Parse(path) }
func ValidName(name string) bool         { return shared.ValidName(name) }
func Validate(f *File) []ValidationError { return shared.Validate(f) }
