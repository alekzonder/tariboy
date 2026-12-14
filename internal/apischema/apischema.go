// Package apischema derives OpenAPI component schemas from Go types. The
// command registry and the module platform share it so that a result schema
// declared in the daemon and one declared in a module are built the same way.
package apischema

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/invopop/jsonschema"
)

const (
	jsonSchemaDefsRef = "#/$defs/"
	openAPIRef        = "#/components/schemas/"
)

// Schema preserves the reflector's parameter type for JSONSchemaExtend methods.
type Schema = jsonschema.Schema

// TrueSchema returns the shared schema that accepts any JSON value.
func TrueSchema() *Schema {
	return jsonschema.TrueSchema
}

// NullableObject describes an inline wire struct whose JSON value may also
// be null. Inline nested objects keep their own nullable declarations.
func NullableObject[T any]() *Schema {
	r := jsonschema.Reflector{Anonymous: true, DoNotReference: true}
	s := r.ReflectFromType(reflect.TypeFor[T]())
	s.Version = ""
	s.Extras = map[string]any{"nullable": true}
	return s
}

// ResultSchemas reflects the named struct t. It returns a reference to the
// struct's component schema and the component schemas of the struct and every
// named type it reaches. Field rules follow encoding/json: the json tag names a
// property, a field without omitempty is required, and a struct allows no
// additional properties. A pointer field must carry omitempty. An invalid type
// panics with a message that names the problem, because it is a programming
// error found at registration.
func ResultSchemas(t reflect.Type) (result map[string]any, schemas map[string]map[string]any) {
	name, schemas, err := resultSchemas(t)
	if err != nil {
		panic(err.Error())
	}
	return map[string]any{"$ref": openAPIRef + name}, schemas
}

func resultSchemas(t reflect.Type) (string, map[string]map[string]any, error) {
	if t.Kind() != reflect.Struct || t.Name() == "" {
		return "", nil, fmt.Errorf("%s is not a named struct", t)
	}
	if err := checkPointerFields(t, map[reflect.Type]bool{}); err != nil {
		return "", nil, err
	}
	data, err := json.Marshal((&jsonschema.Reflector{}).ReflectFromType(t))
	if err != nil {
		return "", nil, err
	}
	// Rewrite JSON Schema references to OpenAPI component references before
	// decoding; a property literally containing the prefix is not expected.
	data = []byte(strings.ReplaceAll(string(data), `"`+jsonSchemaDefsRef, `"`+openAPIRef))
	var root struct {
		Ref  string                    `json:"$ref"`
		Defs map[string]map[string]any `json:"$defs"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return "", nil, err
	}
	name := strings.TrimPrefix(root.Ref, openAPIRef)
	if _, ok := root.Defs[name]; !ok {
		return "", nil, fmt.Errorf("%s produced no component schema", t)
	}
	return name, root.Defs, nil
}

// checkPointerFields enforces the response rule that a pointer field is
// optional: the reflector would otherwise mark a nil-able field required.
func checkPointerFields(t reflect.Type, seen map[reflect.Type]bool) error {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return nil
	}
	seen[t] = true
	for f := range t.Fields() {
		tag := strings.Split(f.Tag.Get("json"), ",")
		if tag[0] == "-" || (!f.IsExported() && !f.Anonymous) {
			continue
		}
		embedded := f.Anonymous && tag[0] == ""
		if f.Type.Kind() == reflect.Pointer && !embedded && !slices.Contains(tag[1:], "omitempty") {
			return fmt.Errorf("%s.%s: pointer field needs omitempty", t.Name(), f.Name)
		}
		if err := checkPointerFields(f.Type, seen); err != nil {
			return err
		}
	}
	return nil
}
