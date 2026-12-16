package protocol

import (
	"bytes"
	"encoding/json"
	"slices"
)

// ExactJSONFields returns the non-null fields of an already syntactically valid
// JSON object. Unknown or repeated keys and non-objects return nil. Callers
// check required fields separately, including those for which zero is valid.
func ExactJSONFields(data []byte, keys ...string) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || !slices.Contains(keys, key) || fields[key] != nil {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil || string(value) == "null" {
			return nil
		}
		fields[key] = value
	}
	return fields
}
