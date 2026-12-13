package modkit

import (
	"bufio"
	"encoding/json"
	"io"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// Stream tokens directly from the response. A single cell can exceed the
// page target, so avoid keeping raw copies of the envelope, result and rows.
func readHandoverReply(body io.Reader) (map[string]any, bool) {
	dec := json.NewDecoder(&handoverText{r: bufio.NewReader(body)})
	dec.UseNumber()
	value, valid := handoverValue(dec, 0)
	env, ok := value.(map[string]any)
	if !valid || !ok || len(env) != 2 {
		return nil, false
	}
	_, err := dec.Token()
	return env, err == io.EOF
}

// Check each decoded key before inserting it, including escaped duplicates
// and nested objects inside error details.
func handoverValue(dec *json.Decoder, depth int) (any, bool) {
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
			value, valid := handoverValue(dec, depth+1)
			if !valid {
				return nil, false
			}
			fields[name] = value
		}
		end, err := dec.Token()
		return fields, err == nil && end == json.Delim('}')
	case json.Delim('['):
		var items []any
		for dec.More() {
			value, valid := handoverValue(dec, depth+1)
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

// encoding/json silently replaces invalid UTF-8 and unpaired surrogate
// escapes with U+FFFD. Validate before decoding so real U+FFFD survives.
// Keep incomplete runes and escapes buffered until the next read.
type handoverText struct {
	r     *bufio.Reader
	valid int
}

func (t *handoverText) Read(dst []byte) (int, error) {
	if t.valid == 0 {
		// The longest unit is a pair of six-byte surrogate escapes.
		_, err := t.r.Peek(12)
		if err != nil && (err != io.EOF || t.r.Buffered() == 0) {
			return 0, err
		}
		raw, _ := t.r.Peek(t.r.Buffered())
		for t.valid < len(raw) {
			width := handoverRuneWidth(raw[t.valid:])
			if width == 0 && err == nil {
				break
			}
			if width <= 0 {
				return 0, errInvalidHandover
			}
			t.valid += width
		}
	}
	n, err := t.r.Read(dst[:min(len(dst), t.valid)])
	t.valid -= n
	return n, err
}

// Return zero for incomplete input and -1 for invalid text. Leave other
// JSON syntax checks to the decoder.
func handoverRuneWidth(src []byte) int {
	if src[0] != '\\' {
		if src[0] < utf8.RuneSelf {
			return 1
		}
		if !utf8.FullRune(src) {
			return 0
		}
		_, width := utf8.DecodeRune(src)
		if width == 1 {
			return -1
		}
		return width
	}
	if len(src) < 2 {
		return 0
	}
	if src[1] != 'u' {
		return 2
	}
	if len(src) < 6 {
		return 0
	}
	first, _ := strconv.ParseUint(string(src[2:6]), 16, 16)
	if !utf16.IsSurrogate(rune(first)) {
		return 6
	}
	if len(src) < 12 {
		return 0
	}
	second, _ := strconv.ParseUint(string(src[8:12]), 16, 16)
	if string(src[6:8]) != `\u` || utf16.DecodeRune(rune(first), rune(second)) == utf8.RuneError {
		return -1
	}
	return 12
}
