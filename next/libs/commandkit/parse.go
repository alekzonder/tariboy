package commandkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

var types = map[string]reflect.Type{
	"string": reflect.TypeFor[string](), "bool": reflect.TypeFor[bool](),
	"int": reflect.TypeFor[int](), "int8": reflect.TypeFor[int8](), "int16": reflect.TypeFor[int16](), "int32": reflect.TypeFor[int32](), "int64": reflect.TypeFor[int64](),
	"uint": reflect.TypeFor[uint](), "uint8": reflect.TypeFor[uint8](), "uint16": reflect.TypeFor[uint16](), "uint32": reflect.TypeFor[uint32](), "uint64": reflect.TypeFor[uint64](),
	"float32": reflect.TypeFor[float32](), "float64": reflect.TypeFor[float64](),
	"json": reflect.TypeFor[json.RawMessage](), "object": reflect.TypeFor[map[string]json.RawMessage](),
}

func (f Field) decode(raw []byte) (any, error) {
	invalid := fmt.Errorf("expected %s for --%s", f.Type, f.Name)
	if !utf8.Valid(raw) || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, invalid
	}
	if f.Repeatable {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return nil, invalid
		}
		values := reflect.MakeSlice(reflect.SliceOf(types[f.Type]), 0, len(items))
		f.Repeatable = false
		for _, item := range items {
			value, err := f.decode(item)
			if err != nil {
				return nil, err
			}
			values = reflect.Append(values, reflect.ValueOf(value))
		}
		return values.Interface(), nil
	}
	dest := reflect.New(types[f.Type])
	if json.Unmarshal(raw, dest.Interface()) != nil {
		return nil, invalid
	}
	value := dest.Elem().Interface()
	if len(f.Enum) > 0 && !slices.Contains(f.Enum, value.(string)) {
		return nil, fmt.Errorf("--%s must be one of %s", f.Name, strings.Join(f.Enum, ", "))
	}
	return value, nil
}

func (c Command) finish(params map[string]any) (map[string]any, error) {
	for _, f := range c.Fields {
		if _, ok := params[f.Key]; ok {
			continue
		}
		if f.Required {
			if f.Positional {
				return nil, fmt.Errorf("required argument <%s> is missing", f.Name)
			}
			return nil, fmt.Errorf("required option --%s is missing", f.Name)
		}
		if f.Default != nil {
			params[f.Key], _ = f.decode(f.Default)
		}
	}
	return params, nil
}

// ValidateParams accepts one JSON object. Unknown and duplicate keys are errors.
func (c Command) ValidateParams(raw []byte) (map[string]any, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	invalid := errors.New("expected a JSON parameter object")
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, invalid
	}
	fields := map[string]Field{}
	for _, f := range c.Fields {
		fields[f.Key] = f
	}
	params := map[string]any{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, invalid
		}
		f, ok := fields[key.(string)]
		if !ok {
			return nil, errors.New("unknown parameter")
		}
		if _, ok = params[f.Key]; ok {
			return nil, fmt.Errorf("duplicate parameter %s", f.Key)
		}
		var data json.RawMessage
		if dec.Decode(&data) != nil {
			return nil, invalid
		}
		params[f.Key], err = f.decode(data)
		if err != nil {
			return nil, err
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil, invalid
	}
	return c.finish(params)
}

func (f Field) acceptsNumericBool(value string) bool {
	return f.NumericBool && (value == "0" || value == "1")
}

func (f Field) parse(value string) (any, error) {
	if !utf8.ValidString(value) {
		return nil, fmt.Errorf("invalid UTF-8 for --%s", f.Name)
	}
	if f.Repeatable {
		if strings.HasPrefix(strings.TrimSpace(value), "[") {
			return f.decode([]byte(value))
		}
		f.Repeatable = false
		item, err := f.parse(value)
		if err != nil {
			return nil, err
		}
		values := reflect.MakeSlice(reflect.SliceOf(types[f.Type]), 1, 1)
		values.Index(0).Set(reflect.ValueOf(item))
		return values.Interface(), nil
	}
	if f.acceptsNumericBool(value) {
		return value == "1", nil
	}
	if f.Type == "string" {
		raw, _ := json.Marshal(value)
		return f.decode(raw)
	}
	return f.decode([]byte(value))
}

func isOption(s string) bool { return len(s) > 1 && s[0] == '-' && (s[1] < '0' || s[1] > '9') }

// Parse consumes application arguments after the CLI has removed global flags.
func (c Command) Parse(args []string) (map[string]any, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	flags := map[string]Field{}
	var positional []Field
	for _, f := range c.Fields {
		flags["--"+f.Name] = f
		if f.Short != "" {
			flags["-"+f.Short] = f
		}
		if f.Positional {
			positional = append(positional, f)
		}
	}
	params := map[string]any{}
	literal := false
	for i := 0; i < len(args); i++ {
		value := args[i]
		var f Field
		if !literal && value == "--" {
			literal = true
			continue
		}
		if !literal && isOption(value) {
			name, v, inline := strings.Cut(value, "=")
			var ok bool
			f, ok = flags[name]
			if !ok {
				return nil, c.unknown(name)
			}
			switch {
			case inline:
				value = v
			case i+1 < len(args) && f.acceptsNumericBool(args[i+1]):
				i++
				value = args[i]
			case f.Type == "bool" && !f.Repeatable:
				value = "true"
			case i+1 == len(args) || isOption(args[i+1]):
				return nil, fmt.Errorf("missing value for %s", name)
			default:
				i++
				value = args[i]
			}
		} else {
			for len(positional) > 0 && params[positional[0].Key] != nil {
				positional = positional[1:]
			}
			if len(positional) == 0 {
				return nil, errors.New("unexpected positional argument")
			}
			f, positional = positional[0], positional[1:]
		}
		item, err := f.parse(value)
		if err != nil {
			return nil, err
		}
		if prev, exists := params[f.Key]; exists {
			if !f.Repeatable {
				return nil, fmt.Errorf("duplicate value for --%s", f.Name)
			}
			item = reflect.AppendSlice(reflect.ValueOf(prev), reflect.ValueOf(item)).Interface()
		}
		params[f.Key] = item
	}
	return c.finish(params)
}
