package modkit

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// Params are the arguments of one command call as they arrive over the JSON
// hop of the gateway: integers are float64, lists a comma-separated string or
// a JSON array. The readers never fail; for an absent key or a value of
// another type they return the zero value. Their semantics are those of
// registry.Params in the daemon, which a test pins value for value.
type Params map[string]any

// String returns the value as sent, without trimming.
func (p Params) String(key string) string {
	s, _ := p[key].(string)
	return s
}

// Trimmed returns the string value without surrounding whitespace.
func (p Params) Trimmed(key string) string { return strings.TrimSpace(p.String(key)) }

// OptString returns nil when the key is absent or not a string, so a caller can
// tell an omitted value from an empty one.
func (p Params) OptString(key string) *string {
	s, ok := p[key].(string)
	if !ok {
		return nil
	}
	return &s
}

// Int64 returns the whole-number value (a number or a numeric string), or zero.
func (p Params) Int64(key string) int64 {
	switch n := p[key].(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || math.Abs(n) > math.MaxInt64 {
			return 0
		}
		return int64(n)
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// Strings reads a list sent as a JSON array or as a comma-separated string.
// Items are trimmed and empty items are dropped.
func (p Params) Strings(key string) []string {
	var items []string
	switch v := p[key].(type) {
	case string:
		items = strings.Split(v, ",")
	case []string:
		items = v
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				items = append(items, s)
			}
		}
	}
	var out []string
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Has reports whether the key carries a value; JSON null counts as absent.
func (p Params) Has(key string) bool { return p[key] != nil }

// Decode converts the value under key into out through its JSON form.
func (p Params) Decode(key string, out any) error {
	raw, err := json.Marshal(p[key])
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
