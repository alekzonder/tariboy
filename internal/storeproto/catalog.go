package storeproto

import (
	"encoding/json"
	"errors"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const (
	CatalogReadService = "catalog.read"
	CatalogAddService  = "catalog.add"
)

// CatalogReadRequest asks for the ordered catalog with Git resolution during
// setup. Status checks use the lightweight registration lookup instead.
type CatalogReadRequest struct {
	Setup bool `json:"setup"`
}

// RegistrationSource contains only the fields used to match a Store.
type RegistrationSource struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type CatalogReadResult struct {
	Registrations []RegistrationSource `json:"registrations"`
}

// CatalogAddRequest registers one Store and returns its Registration.
type CatalogAddRequest struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Ref    string `json:"ref"`
}

func (r *CatalogReadRequest) UnmarshalJSON(data []byte) error {
	fields := modproto.ExactJSONFields(data, "setup")
	var req CatalogReadRequest
	if json.Unmarshal(fields["setup"], &req.Setup) != nil {
		return errors.New("invalid catalog read request")
	}
	*r = req
	return nil
}

func (r *CatalogAddRequest) UnmarshalJSON(data []byte) error {
	type request CatalogAddRequest
	var req request
	if !modproto.ValidUnicodeJSON(data) || len(modproto.ExactJSONFields(data, "name", "source", "ref")) != 3 ||
		json.Unmarshal(data, &req) != nil {
		return errors.New("invalid catalog add request")
	}
	*r = CatalogAddRequest(req)
	return nil
}
