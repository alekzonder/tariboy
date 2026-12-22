package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

func TemplateHash(entries []TemplateEntry) (string, error) {
	canonical, err := json.Marshal(struct {
		SchemaVersion int             `json:"schema_version"`
		Entries       []TemplateEntry `json:"entries"`
	}{2, entries})
	if err != nil {
		return "", err
	}
	return sha256hex(canonical), nil
}

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
