package moduleconfig

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Setting struct {
	Key   string `json:"key"`
	Type  string `json:"type"`
	Value string `json:"value"`
	Label string `json:"label"`
	Hint  string `json:"hint"`
}

var ErrConflict = errors.New("module configuration changed")

// A process-local key keeps the revision from exposing a guessable hash of secrets.
var revisionKey = []byte(rand.Text())

func (f *File) revision(raw []byte) string {
	h := hmac.New(sha256.New, revisionKey)
	h.Write([]byte(f.data.Name() + "\x00"))
	h.Write(f.schemaID[:])
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

// Settings returns the effective non-secret fields and an opaque revision.
func (f *File) Settings() ([]Setting, string, error) {
	raw, err := f.read()
	if err != nil {
		return nil, "", err
	}
	values, err := f.schema.decode(raw)
	if err != nil {
		return nil, "", err
	}
	fields := f.schema.flatten(nil, "", values)
	slices.SortFunc(fields, func(a, b Setting) int { return strings.Compare(a.Key, b.Key) })
	return fields, f.revision(raw), nil
}

func (f field) flatten(out []Setting, prefix string, values map[string]any) []Setting {
	for key, child := range f.Properties {
		if child.Secret {
			continue
		}
		if child.Type == "object" {
			out = child.flatten(out, prefix+key+".", values[key].(map[string]any))
			continue
		}
		out = append(out, Setting{prefix + key, child.Type, fmt.Sprint(values[key]), child.Label, child.Hint})
	}
	return out
}

// Configure applies a batch only if the schema and file still match Settings.
func (f *File) Configure(revision string, changes map[string]string) error {
	if len(changes) == 0 {
		return &ValidationError{filename, "no changes"}
	}
	return f.update(&revision, changes)
}

func (f *File) update(revision *string, changes map[string]string) error {
	lock, err := f.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	raw, err := f.read()
	if err != nil {
		return err
	}
	if revision != nil && *revision != f.revision(raw) {
		return ErrConflict
	}
	obj, err := f.schema.decode(raw)
	if err != nil {
		return err
	}
	for k, v := range changes {
		if err = f.schema.set(obj, k, v); err != nil {
			return err
		}
	}
	return f.save(obj)
}
