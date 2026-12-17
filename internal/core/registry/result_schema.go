package registry

import (
	"fmt"
	"reflect"

	"github.com/alekzonder/tariboy/sdk/apischema"
)

// WithResult declares the named struct T, or a slice of one, as c's result
// type: it derives the OpenAPI component schemas of the struct and every named
// type it reaches, points ResultSchema at the struct's component (or an array
// of it), and adds the components to Schemas. Field
// rules follow encoding/json: the json tag names a property, a field without
// omitempty is required, and a struct allows no additional properties. A
// pointer field must carry omitempty. An enum is a string type whose
// JSONSchemaExtend method sets Enum. An invalid type panics at registration.
func WithResult[T, C any](c Command[C]) Command[C] {
	t := reflect.TypeFor[T]()
	array := t.Kind() == reflect.Slice
	if array {
		t = t.Elem()
	}
	result, schemas := reflectResult(c.Path, t)
	if c.Schemas == nil {
		c.Schemas = map[string]map[string]any{}
	}
	for component, schema := range schemas {
		if existing, ok := c.Schemas[component]; ok && !reflect.DeepEqual(existing, schema) {
			panic(fmt.Sprintf("%s result: component schema %s already declared differently", c.Path, component))
		}
		c.Schemas[component] = schema
	}
	c.ResultSchema = result
	if array {
		c.ResultSchema = map[string]any{"type": "array", "items": c.ResultSchema}
	}
	return c
}

// reflectResult runs apischema.ResultSchemas and adds the command path to the
// message of its panic.
func reflectResult(path string, t reflect.Type) (result map[string]any, schemas map[string]map[string]any) {
	defer func() {
		if r := recover(); r != nil {
			panic(fmt.Sprintf("%s result: %v", path, r))
		}
	}()
	return apischema.ResultSchemas(t)
}
