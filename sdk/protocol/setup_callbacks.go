package protocol

import (
	"errors"
	"time"
)

// Both sides match the built-in source even when a test host uses a local copy.
const (
	DefaultStoreName   = "tariboy"
	DefaultStoreSource = "https://github.com/alekzonder/tariboy-store.git"
	StarterImage       = "basic"
)

type SetupClaimRequest struct{}

// Claimed is true for at most one caller over the daemon's lifetime.
// Automatic and the resolved settings are also available on module restart.
type SetupClaimResult struct {
	Source             string        `json:"source"`
	Automatic          bool          `json:"automatic"`
	Claimed            bool          `json:"claimed"`
	CatalogStartupWait time.Duration `json:"catalog_startup_wait_ns"`
}

type SetupFactsRequest struct{}

type SetupFactsResult struct {
	Marker string     `json:"marker"`
	Tags   []SetupTag `json:"tags"`
}

type SetupTag struct {
	Tag     string `json:"tag"`
	BuiltAt string `json:"built_at"`
}

type SetupToolsRequest struct{}

type SetupToolsResult struct {
	Tools     []SetupTool `json:"tools"`
	Harnesses []SetupTool `json:"harnesses"`
}

type SetupTool struct {
	Name    string `json:"name"`
	Found   bool   `json:"found"`
	Install string `json:"install"`
}

type SetupCatalogRequest struct {
	Setup bool `json:"setup"`
}

type SetupCatalogResult struct {
	Registrations []SetupRegistration `json:"registrations"`
}

type SetupRegistration struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type SetupRegisterRequest struct{}

type SetupRegisterResult struct {
	Name    string `json:"name"`
	Removed bool   `json:"removed"`
}

type SetupBuildRequest struct {
	Store string `json:"store"`
}

type SetupBuildResult = StoreCallbackResult

func (r *SetupCatalogRequest) UnmarshalJSON(data []byte) error {
	type request SetupCatalogRequest
	return decodeProjectionFields(data, (*request)(r), "setup")
}

func (r *SetupBuildRequest) UnmarshalJSON(data []byte) error {
	type request SetupBuildRequest
	return decodeProjectionFields(data, (*request)(r), "store")
}

func (r *SetupRegisterResult) UnmarshalJSON(data []byte) error {
	type result SetupRegisterResult
	if decodeProjectionFields(data, (*result)(r), "name", "removed") != nil || r.Removed != (r.Name == "") {
		return errors.New("invalid setup registration result")
	}
	return nil
}
