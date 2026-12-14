package modproto

import "fmt"

// MaxLatestImages bounds the number of distinct names in one request.
const MaxLatestImages = 512

type LatestImagesRequest struct {
	Names []string `json:"names"`
}

type LatestImagesResponse struct {
	Rows []LatestImage `json:"rows"`
}

// LatestImage describes the published latest tag for one image name.
type LatestImage struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Version string `json:"version"`
	Error   string `json:"error"`
}

func (r *LatestImagesResponse) UnmarshalJSON(data []byte) error {
	type response LatestImagesResponse
	return decodeProjectionFields(data, (*response)(r), "rows")
}

func (r *LatestImage) UnmarshalJSON(data []byte) error {
	type row LatestImage
	return decodeProjectionFields(data, (*row)(r), "name", "status", "version", "error")
}

// Validate checks that every requested name has one consistent result in order.
func (r LatestImagesResponse) Validate(names []string) error {
	if len(r.Rows) != len(names) {
		return fmt.Errorf("latest images: got %d rows for %d names", len(r.Rows), len(names))
	}
	for i, row := range r.Rows {
		if row.Name != names[i] {
			return fmt.Errorf("latest images: unexpected name at row %d", i)
		}
		if !row.validStatus() {
			return fmt.Errorf("latest images: invalid status or fields at row %d", i)
		}
	}
	return nil
}

func (r LatestImage) validStatus() bool {
	switch r.Status {
	case "built":
		return r.Version != "" && r.Error == ""
	case "error":
		return r.Version == "" && r.Error != ""
	case "missing", "unversioned":
		return r.Version == "" && r.Error == ""
	default:
		return false
	}
}
