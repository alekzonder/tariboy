package moduleapi

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"github.com/alekzonder/tariboy/sdk/apischema"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

var wildcard = regexp.MustCompile(`\{([^}]+)\}`)

// imageTransferFrame marks the binary side of an image transfer in the route table.
type imageTransferFrame struct{}

// OpenAPI describes the module API as an OpenAPI 3 document built from the
// route table. Each operation carries its permission in x-permission.
func OpenAPI() map[string]any {
	paths := map[string]any{}
	components := map[string]any{}
	for _, rt := range routes {
		path := modproto.APIPrefix + rt.path
		op := map[string]any{
			"summary":      rt.summary,
			"operationId":  rt.operation,
			"x-permission": rt.permission,
			"security":     []any{map[string]any{"bearerAuth": []any{}}},
			"responses": map[string]any{
				"200":     map[string]any{"description": "Success", "content": resultContent(rt, components)},
				"default": map[string]any{"description": "Typed error", "content": jsonContent(errorEnvelope())},
			},
		}
		if rt.permission == servicePermission {
			op["x-public-permission"] = modproto.PermServicesCallPrefix + "{module}:{service}"
		}
		if params := append(pathParams(rt.path), queryParams(rt.query)...); len(params) > 0 {
			op["parameters"] = params
		}
		if rt.request != nil {
			op["requestBody"] = map[string]any{"required": true, "content": requestContent(rt, components)}
		}
		entry, _ := paths[path].(map[string]any)
		if entry == nil {
			entry = map[string]any{}
			paths[path] = entry
		}
		entry[strings.ToLower(rt.method)] = op
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": "tariboyd module API", "version": "v1"},
		"paths":   paths,
		"components": map[string]any{
			"schemas": components,
			"securitySchemes": map[string]any{"bearerAuth": map[string]any{
				"type": "http", "scheme": "bearer",
				"description": "The per-life plugin token; X-Plugin-Token is accepted as well."}},
		},
	}
}

func routeSchemas(t reflect.Type) (map[string]any, map[string]map[string]any) {
	// Service and command replies pass through provider-defined objects.
	if t == reflect.TypeFor[json.RawMessage]() {
		return map[string]any{"type": "object"}, nil
	}
	return apischema.ResultSchemas(t)
}

// merge adds component schemas. Schemas are named by their Go type name, so
// two types of one name in different packages would overwrite each other; a
// different schema under a taken name panics, which the snapshot test catches.
func merge(into map[string]any, schemas map[string]map[string]any) {
	for name, s := range schemas {
		if old, ok := into[name]; ok && !reflect.DeepEqual(old, s) {
			panic("module OpenAPI: two different schemas are named " + name)
		}
		into[name] = s
	}
}

func pathParams(path string) []any {
	var params []any
	for _, m := range wildcard.FindAllStringSubmatch(path, -1) {
		params = append(params, map[string]any{"name": m[1], "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
	}
	return params
}

func queryParams(query []queryParam) []any {
	var params []any
	for _, q := range query {
		params = append(params, map[string]any{"name": q.name, "in": "query", "required": false,
			"description": q.description, "schema": map[string]any{"type": q.typ}})
	}
	return params
}

func jsonContent(schema map[string]any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

func imageContent() map[string]any {
	return map[string]any{imageMediaType: map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}
}

func requestContent(rt route, components map[string]any) map[string]any {
	if _, ok := rt.request.(imageTransferFrame); ok {
		return imageContent()
	}
	body, schemas := routeSchemas(reflect.TypeOf(rt.request))
	merge(components, schemas)
	return jsonContent(body)
}

func resultContent(rt route, components map[string]any) map[string]any {
	if _, ok := rt.result.(imageTransferFrame); ok {
		return imageContent()
	}
	result, schemas := routeSchemas(rt.resultType())
	merge(components, schemas)
	if rt.list {
		result = map[string]any{"type": "array", "items": result}
	}
	return jsonContent(resultEnvelope(result))
}

func resultEnvelope(result map[string]any) map[string]any {
	return map[string]any{"type": "object", "required": []string{"ok", "result"},
		"properties": map[string]any{"ok": map[string]any{"type": "boolean"}, "result": result}}
}

func errorEnvelope() map[string]any {
	return map[string]any{"type": "object", "required": []string{"ok", "error"}, "properties": map[string]any{
		"ok": map[string]any{"type": "boolean"},
		"error": map[string]any{"type": "object", "required": []string{"code", "message"}, "properties": map[string]any{
			"code": map[string]any{"type": "string"}, "message": map[string]any{"type": "string"},
			"details": map[string]any{"type": "object"}}}}}
}
