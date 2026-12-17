// Package diagnostickit separates public findings from private error causes.
package diagnostickit

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

type Diagnostic struct {
	Code    string            `json:"code"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Field   string            `json:"field,omitempty"`
	File    string            `json:"file,omitempty"`
	Line    int               `json:"line,omitempty"`
	Details map[string]string `json:"details,omitempty"`
	Hint    string            `json:"hint,omitempty"`
	cause   error
}

var sensitive = regexp.MustCompile(`(?i)://|bearer\s|(?:password|token|secret|api[_-]?key|authorization)\s*[:=]|sk-[a-z0-9_-]{10,}`)
var codePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)

func clean(s string) string {
	if len(s) > 1024 || sensitive.MatchString(s) {
		return "[redacted]"
	}
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, s)
}

func New(code, message string) *Diagnostic {
	if !codePattern.MatchString(code) || sensitive.MatchString(code) {
		code = "internal_error"
	}
	return &Diagnostic{Code: code, Message: clean(message), Level: "error"}
}

func (d *Diagnostic) Error() string                  { return clean(d.Message) }
func (d *Diagnostic) Unwrap() error                  { return d.cause }
func (d *Diagnostic) WithCause(e error) *Diagnostic  { d.cause = e; return d }
func (d *Diagnostic) WithField(s string) *Diagnostic { d.Field = clean(s); return d }
func (d *Diagnostic) WithFile(s string) *Diagnostic  { d.File = clean(s); return d }
func (d *Diagnostic) WithLine(n int) *Diagnostic     { d.Line = max(n, 0); return d }
func (d *Diagnostic) WithHint(s string) *Diagnostic  { d.Hint = clean(s); return d }
func (d *Diagnostic) WithDetail(key, value string) *Diagnostic {
	switch key {
	case "path", "stage", "expected", "actual_type":
		if d.Details == nil {
			d.Details = make(map[string]string)
		}
		d.Details[key] = clean(value)
	}
	return d
}

func (d Diagnostic) projected() Diagnostic {
	p := New(d.Code, d.Message).WithField(d.Field).WithFile(d.File).WithLine(d.Line).WithHint(d.Hint)
	if d.Level == "warning" || d.Level == "info" {
		p.Level = d.Level
	}
	for key, value := range d.Details {
		p.WithDetail(key, value)
	}
	return *p
}

func (d Diagnostic) MarshalJSON() ([]byte, error) {
	type wire Diagnostic
	return json.Marshal(wire(d.projected()))
}

// Public walks wrappers and joins. A finding's private cause stays private.
func Public(err error) []Diagnostic {
	var out []Diagnostic
	remaining := 128
	var visit func(error)
	visit = func(e error) {
		if e == nil || remaining == 0 || len(out) == 16 {
			return
		}
		remaining--
		switch v := e.(type) {
		case *Diagnostic:
			if v != nil {
				out = append(out, v.projected())
			}
		case interface{ Unwrap() []error }:
			for _, child := range v.Unwrap() {
				if remaining == 0 || len(out) == 16 {
					break
				}
				visit(child)
			}
		case interface{ Unwrap() error }:
			visit(v.Unwrap())
		}
	}
	visit(err)
	return out
}
