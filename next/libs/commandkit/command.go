// Package commandkit describes operator commands independently of their transport.
package commandkit

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Command struct {
	Output      *Output  `json:"output,omitempty"`
	Path        string   `json:"path"`
	Summary     string   `json:"summary"`
	Description string   `json:"description,omitempty"`
	Model       string   `json:"model"`
	Watchable   bool     `json:"watchable,omitempty"`
	Examples    []string `json:"examples,omitempty"`
	Related     []string `json:"related,omitempty"`
	Fields      []Field  `json:"fields,omitempty"`
}

type Field struct {
	Key         string          `json:"key"`
	Name        string          `json:"name"`
	Short       string          `json:"short,omitempty"`
	Type        string          `json:"type"`
	Help        string          `json:"help,omitempty"`
	Positional  bool            `json:"positional,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Stdin       bool            `json:"stdin,omitempty"`
	NumericBool bool            `json:"numeric_bool,omitempty"`
	Repeatable  bool            `json:"repeatable,omitempty"`
	Enum        []string        `json:"enum,omitempty"`
	Default     json.RawMessage `json:"default,omitempty"`
}

type Option interface{ apply(*Command) error }
type option func(*Command) error

func (o option) apply(c *Command) error { return o(c) }
func Summary(s string) Option           { return option(func(c *Command) error { c.Summary = s; return nil }) }
func Description(s string) Option {
	return option(func(c *Command) error { c.Description = s; return nil })
}
func Examples(s ...string) Option {
	return option(func(c *Command) error { c.Examples = s; return nil })
}
func Related(paths ...string) Option {
	return option(func(c *Command) error { c.Related = paths; return nil })
}
func Watchable() Option  { return option(func(c *Command) error { c.Watchable = true; return nil }) }
func Background() Option { return model("operation") }
func Local() Option      { return model("local") }
func Stream() Option     { return model("stream") }
func model(name string) Option {
	return option(func(c *Command) error {
		if c.Model != "" {
			return errors.New("conflicting execution models")
		}
		c.Model = name
		return nil
	})
}

type Parameter struct{ field Field }

func Flag(key string) Parameter {
	return Parameter{Field{Key: key, Name: strings.ReplaceAll(key, "_", "-")}}
}
func Arg(key string) Parameter { p := Flag(key); p.field.Positional = true; return p }

// NumericBool allows a following 0 or 1 when it cannot be a positional argument.
func (p Parameter) NumericBool() Parameter     { p.field.NumericBool = true; return p }
func (p Parameter) Required() Parameter        { p.field.Required = true; return p }
func (p Parameter) Help(s string) Parameter    { p.field.Help = s; return p }
func (p Parameter) Name(s string) Parameter    { p.field.Name = s; return p }
func (p Parameter) Short(s string) Parameter   { p.field.Short = s; return p }
func (p Parameter) Enum(s ...string) Parameter { p.field.Enum = s; return p }
func (p Parameter) Default(v any) Parameter {
	b, err := json.Marshal(v)
	if err != nil {
		b = json.RawMessage("null")
	}
	p.field.Default = b
	return p
}
func (p Parameter) apply(c *Command) error { c.Fields = append(c.Fields, p.field); return nil }

// Define exposes only explicitly selected JSON fields of T.
func Define[T any](path string, options ...Option) (Command, error) {
	c := Command{Path: path}
	for _, o := range options {
		if o == nil {
			return Command{}, errors.New("nil command option")
		}
		if err := o.apply(&c); err != nil {
			return Command{}, err
		}
	}
	if c.Model == "" {
		c.Model = "request"
	}
	t := reflect.TypeFor[T]()
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return Command{}, errors.New("parameters must be a struct")
	}
	fields := map[string]reflect.Type{}
	collect(t, fields, nil)
	for i := range c.Fields {
		f := &c.Fields[i]
		typ := fields[f.Key]
		if typ == nil {
			return Command{}, fmt.Errorf("unknown or ambiguous parameter %q", f.Key)
		}
		if f.Default != nil && json.Unmarshal(f.Default, reflect.New(typ).Interface()) != nil {
			return Command{}, fmt.Errorf("invalid default for %s", f.Key)
		}
		f.Type, f.Repeatable = fieldType(typ)
	}
	return c, c.Validate()
}

func collect(t reflect.Type, fields map[string]reflect.Type, parents []reflect.Type) {
	if slices.Contains(parents, t) {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		key, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if key == "-" {
			continue
		}
		typ := f.Type
		if typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if f.Anonymous && key == "" && typ.Kind() == reflect.Struct {
			collect(typ, fields, append(parents, t))
			continue
		}
		if !f.IsExported() {
			continue
		}
		if key == "" {
			key = f.Name
		}
		if _, exists := fields[key]; exists || slices.Contains(strings.Split(opts, ","), "string") {
			typ = nil
		}
		fields[key] = typ
	}
}

func fieldType(t reflect.Type) (string, bool) {
	if t == reflect.TypeFor[time.Time]() {
		return "string", false
	}
	if t == reflect.TypeFor[json.RawMessage]() || t == reflect.TypeFor[any]() {
		return "json", false
	}
	if t.Kind() == reflect.Slice {
		if t.Elem().Kind() == reflect.Uint8 {
			return "string", false
		}
		if t.Elem().Kind() == reflect.Slice {
			return "json", true
		}
		kind, _ := fieldType(t.Elem())
		return kind, true
	}
	switch t.Kind() {
	case reflect.Map, reflect.Struct:
		return "object", false
	default:
		return t.Kind().String(), false
	}
}

var (
	pathPattern  = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)*$`)
	keyPattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	shortPattern = regexp.MustCompile(`^[a-zA-Z]$`)
)

func safeText(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

// Validate checks a descriptor again after discovery or JSON decoding.
func (c Command) Validate() error {
	if c.Output != nil {
		if err := c.Output.validate(); err != nil {
			return err
		}
	}
	b, err := json.Marshal(c)
	if err != nil || len(b) > 65536 || !pathPattern.MatchString(c.Path) || strings.TrimSpace(c.Summary) == "" {
		return errors.New("invalid or oversized command description")
	}
	if !slices.Contains([]string{"request", "local", "operation", "stream"}, c.Model) || c.Watchable && c.Model != "request" {
		return errors.New("invalid execution model")
	}
	for _, s := range append([]string{c.Summary, c.Description}, c.Examples...) {
		if !safeText(s) {
			return errors.New("invalid command text")
		}
	}
	for _, p := range c.Related {
		if !pathPattern.MatchString(p) {
			return errors.New("invalid related command")
		}
	}
	names := map[string]bool{"--help": true, "-h": true, "--debug": true, "--verbose": true, "-v": true, "--json": true, "--detach": true, "--watch": true}
	optional := false
	stdin := false
	for _, f := range c.Fields {
		if f.Stdin {
			if stdin {
				return errors.New("stdin requires a single required string flag")
			}
			stdin = true
		}
		if err := f.validate(); err != nil {
			return err
		}
		for _, name := range []string{f.Key, "--" + f.Name, "-" + f.Short} {
			if name == "-" {
				continue
			}
			if names[name] {
				return fmt.Errorf("duplicate or reserved name %s", name)
			}
			names[name] = true
		}
		if f.Positional {
			if optional && f.Required {
				return errors.New("required argument follows optional argument")
			}
			optional = !f.Required
		}
	}
	return nil
}

func (f Field) validate() error {
	if f.Stdin && (f.Type != "string" || !f.Required || f.Repeatable || f.Positional || len(f.Enum) > 0) {
		return errors.New("stdin requires a required string flag")
	}
	if !keyPattern.MatchString(f.Key) || !keyPattern.MatchString(f.Name) || f.Short != "" && !shortPattern.MatchString(f.Short) || !safeText(f.Help) {
		return errors.New("invalid parameter name or help")
	}
	if types[f.Type] == nil || f.NumericBool && (f.Type != "bool" || f.Repeatable) {
		return fmt.Errorf("invalid type for --%s", f.Name)
	}
	seen := map[string]bool{}
	for _, s := range f.Enum {
		if f.Type != "string" || !safeText(s) || seen[s] {
			return fmt.Errorf("invalid enum for --%s", f.Name)
		}
		seen[s] = true
	}
	if f.Default != nil {
		if _, err := f.decode(f.Default); err != nil || f.Required || !safeText(string(f.Default)) {
			return fmt.Errorf("invalid default for --%s", f.Name)
		}
	}
	return nil
}
