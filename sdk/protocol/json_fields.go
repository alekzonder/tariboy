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

// DecodeUniqueValue checks each decoded key before inserting it, including escaped duplicates
// and nested objects inside error details.
func DecodeUniqueValue(dec *json.Decoder, depth int) (any, bool) {
	token, err := dec.Token()
	if err != nil {
		return nil, false
	}
	// Decoder.Token bypasses the nesting limit applied by json.Unmarshal.
	const maxDepth = 10000
	if _, compound := token.(json.Delim); compound && depth >= maxDepth {
		return nil, false
	}
	switch token {
	case json.Delim('{'):
		fields := make(map[string]any)
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok {
				return nil, false
			}
			if _, duplicate := fields[name]; duplicate {
				return nil, false
			}
			value, valid := DecodeUniqueValue(dec, depth+1)
			if !valid {
				return nil, false
			}
			fields[name] = value
		}
		end, err := dec.Token()
		return fields, err == nil && end == json.Delim('}')
	case json.Delim('['):
		items := []any{}
		for dec.More() {
			value, valid := DecodeUniqueValue(dec, depth+1)
			if !valid {
				return nil, false
			}
			items = append(items, value)
		}
		end, err := dec.Token()
		return items, err == nil && end == json.Delim(']')
	default:
		return token, true
	}
}
