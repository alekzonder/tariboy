// Package storeproto defines the Store catalog data shared with its consumers.
package storeproto

// Registration describes a Store. Ref is the branch, tag or commit of its
// managed clone, or "" for the default branch. Commit is the checked-out
// commit, or "" for a local Store without Git.
type Registration struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Path   string `json:"path"`
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
}
