package transport

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/alekzonder/tariboy/next/internal/contract"
)

type schema = map[string]any

func ref(name string) schema { return schema{"$ref": contract.Ref + name} }

func object(props schema, required ...string) schema {
	return schema{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

func content(body schema) schema { return schema{"application/json": schema{"schema": body}} }

func responses(statuses ...int) schema {
	out := schema{}
	for _, code := range statuses {
		out[strconv.Itoa(code)] = schema{"description": http.StatusText(code)}
	}
	return out
}

func post(id string, params, result schema, codes ...int) schema {
	replies := responses(codes...)
	replies["200"] = schema{"description": "OK", "content": content(result)}
	return schema{"operationId": id, "requestBody": schema{"required": true, "content": content(params)}, "responses": replies}
}

// OpenAPI publishes one operator listener. Zero selects the offline union.
func OpenAPI(kind Listener) ([]byte, error) {
	listeners := map[Listener]string{Unix: "unix", Local: "local", Legacy: "legacy", Public: "secure"}
	if kind != 0 && listeners[kind] == "" {
		return nil, fmt.Errorf("no operator contract for listener %d", kind)
	}
	modes := []string{"unix", "local", "legacy", "secure"}
	if kind != 0 {
		modes = []string{listeners[kind]}
	}
	defs, paths, schemes := schema{}, schema{}, schema{}
	bearer := schema{"bearer": []string{}}
	secure := schema{"mtls": []string{}, "bearer": []string{}}
	var security []schema
	if kind == 0 || kind == Unix || kind == Local {
		security = append(security, schema{})
	}
	if kind == 0 || kind == Legacy {
		security = append(security, bearer)
	}
	if kind == 0 || kind == Public {
		security = append(security, secure)
	}
	if kind == 0 || kind == Legacy || kind == Public {
		schemes["ticket"] = schema{"type": "apiKey", "in": "header", "name": "Sec-WebSocket-Protocol", "description": "tariboy.v1, ticket.<base64url> from POST /ws-ticket"}
		schemes["bearer"] = schema{"type": "http", "scheme": "bearer"}
		ticketModes := []string{"legacy", "secure"}
		ticketAccess := []schema{bearer, secure}
		if kind != 0 {
			ticketModes, ticketAccess = modes, security
		}
		op := ticketOperation(defs)
		op["x-tariboy-listeners"], op["security"] = ticketModes, ticketAccess
		paths["/ws-ticket"] = schema{"post": op}
	}
	if kind == 0 || kind == Public {
		schemes["mtls"] = schema{"type": "mutualTLS"}
		accountOperations(paths, defs, secure)
	}
	socketAccess := security
	if kind == 0 || kind == Legacy {
		socketAccess = append(socketAccess, schema{"ticket": []string{}})
	}
	if kind == 0 || kind == Public {
		socketAccess = append(socketAccess, schema{"ticket": []string{}, "mtls": []string{}})
	}
	attachmentOperations(paths, defs)
	telemetryOperations(paths)
	transportOperations(paths, defs, kind, socketAccess)
	return json.Marshal(schema{
		"openapi": "3.1.1", "info": schema{"title": "Tariboy HTTP", "version": contract.Version},
		"x-tariboy-listeners": modes, "security": security, "paths": paths,
		"components": schema{"schemas": defs, "securitySchemes": schemes},
	})
}

func attachmentOperations(paths, defs schema) {
	text := schema{"type": "string"}
	size := schema{"type": "integer", "minimum": 0, "maximum": 25 << 20}
	files := func(item schema) schema {
		return schema{"type": "array", "items": item, "minItems": 1, "maxItems": 8}
	}
	defs["AttachmentInput"] = object(schema{"name": text, "size": size}, "name", "size")
	defs["AttachmentMetadata"] = object(schema{
		"thread_id": text, "installation_id": text, "principal_id": text, "cwd": text,
		"files": files(ref("AttachmentInput")),
	}, "thread_id", "installation_id", "principal_id", "cwd", "files")
	defs["AttachmentFile"] = object(schema{"name": text, "size": size, "path": text}, "name", "size", "path")
	defs["AttachmentBatch"] = object(schema{
		"batch_id": text, "expires_at": schema{"type": "string", "format": "date-time"},
		"files": files(ref("AttachmentFile")), "suffix": text,
	}, "batch_id", "expires_at", "files", "suffix")

	body := object(schema{
		"metadata": ref("AttachmentMetadata"),
		"file":     files(schema{"type": "string", "format": "binary"}),
	}, "metadata", "file")
	defs["AttachmentError"] = object(schema{"code": text}, "code")
	operation := func(id string, params, result schema) schema {
		op := post(id, params, result, 401, 403)
		replies := op["responses"].(schema)
		for _, code := range []int{400, 404, 405, 409, 413, 415, 429, 500, 507} {
			replies[strconv.Itoa(code)] = schema{"description": http.StatusText(code), "content": content(ref("AttachmentError"))}
		}
		return op
	}
	upload := operation("uploadThreadAttachments", nil, ref("AttachmentBatch"))
	upload["description"] = "Send metadata as JSON first (8 KiB maximum), then one file part per entry in order. Total file size at most 50 MiB."
	upload["requestBody"] = schema{"required": true, "content": schema{"multipart/form-data": schema{"schema": body}}}
	paths["/thread-attachments"] = schema{"post": upload}
	params := object(schema{"thread_id": text, "batch_ids": schema{"type": "array", "items": text, "minItems": 1, "maxItems": 20}}, "thread_id", "batch_ids")
	result := object(schema{"batches": schema{"type": "array", "items": ref("AttachmentBatch")}}, "batches")
	paths["/thread-attachments/info"] = schema{"post": operation("threadAttachmentsInfo", params, result)}
}

func ticketOperation(defs schema) schema {
	p := object(schema{"target": schema{"type": "string", "enum": []string{"rpc", "terminal"}}, "id": schema{"type": "string", "minLength": 1}, "run_id": schema{"type": "string", "minLength": 1, "description": "Required with a thread ID, omitted with an iteration ID."}}, "target")
	p["if"] = schema{"properties": schema{"target": schema{"const": "terminal"}}}
	p["then"] = schema{"required": []string{"id"}}
	p["else"] = schema{"properties": schema{"id": false, "run_id": false}}
	defs["WsTicketParams"] = p
	defs["WsTicketResult"] = object(schema{"ticket": schema{"type": "string"}, "expires_in": schema{"type": "integer", "const": int(ticketLifetime.Seconds())}}, "ticket", "expires_in")
	op := post("wsTicket", ref("WsTicketParams"), ref("WsTicketResult"), 400, 401, 403, 405, 429, 503)
	op["description"] = "Requires an allowed browser Origin. Use the ticket once in the WebSocket subprotocols tariboy.v1 and ticket.<base64url> with the same Host, Origin and client certificate."
	op["parameters"] = []schema{{"name": "Origin", "in": "header", "required": true, "schema": schema{"type": "string"}}}
	return op
}

func accountOperations(paths, defs, secure schema) {
	text := schema{"type": "string"}
	defs["LoginParams"] = object(schema{"user": text, "password": text}, "user", "password")
	defs["LoginResult"] = object(schema{"token": text}, "token")
	login := post("login", ref("LoginParams"), ref("LoginResult"), 400, 401, 403, 429, 503)
	login["security"] = []schema{{"mtls": []string{}}}
	login["x-tariboy-listeners"] = []string{"secure"}
	paths["/login"] = schema{"post": login}

	actions := schema{}
	var params, results []schema
	add := func(action string, body, result schema, required ...string) {
		service, op, _ := strings.Cut(action, ".")
		title := func(s string) string {
			if s == "" {
				return ""
			}
			return strings.ToUpper(s[:1]) + s[1:]
		}
		name := title(service) + title(op)
		body["action"] = schema{"type": "string", "const": action}
		defs[name+"Params"] = object(body, append([]string{"action"}, required...)...)
		defs[name+"Result"] = result
		p, r := ref(name+"Params"), ref(name+"Result")
		params = append(params, p)
		results = append(results, r)
		actions[action] = schema{"params": p, "result": r}
	}
	ok := object(schema{"status": schema{"type": "string", "const": "ok"}}, "status")
	add("logout", schema{}, ok)
	add("password.change", schema{"current": text, "password": text}, object(schema{"id": text}, "id"), "current", "password")
	add("token.create", schema{"name": text, "ttl": text}, object(schema{"id": text, "token": text}, "id", "token"), "name")
	date := schema{"type": "string", "format": "date-time"}
	for _, resource := range []string{"cert", "session", "token"} {
		fields := schema{"id": text, "user": text, "name": text, "created": date, "expires": date, "revoked": date}
		required := []string{"id", "user", "name", "created"}
		if resource == "cert" {
			fields["fingerprint"], fields["issuer"], fields["serial"] = text, text, text
			required = append(required, "fingerprint", "issuer", "serial", "expires")
		} else {
			fields["touched"] = date
			required = append(required, "touched")
		}
		add(resource+".list", schema{}, schema{"type": "array", "items": object(fields, required...)})
		add(resource+".revoke", schema{"id": text}, ok, "id")
	}
	auth := post("auth", schema{"oneOf": params}, schema{"anyOf": results}, 400, 401, 403, 429, 503)
	auth["x-tariboy-actions"] = actions
	auth["description"] = "Self-service only. Password changes, logout and API token creation require a login session."
	auth["security"] = []schema{secure}
	auth["x-tariboy-listeners"] = []string{"secure"}
	paths["/auth"] = schema{"post": auth}
}

func transportOperations(paths, defs schema, kind Listener, security []schema) {
	text := schema{"type": "string"}
	for path, id := range map[string]string{
		"/openrpc.json": "openRpc", "/api/core/openrpc.json": "coreOpenRpc",
		"/api/modules/{name}/openrpc.json": "moduleOpenRpc", "/openapi.json": "openApi",
	} {
		replies := responses(401, 403, 404, 405, 500, 503)
		replies["200"] = schema{"description": "Current API contract", "content": content(schema{"type": "object"})}
		op := schema{"operationId": id, "responses": replies}
		if strings.Contains(path, "{name}") {
			op["parameters"] = []schema{{"name": "name", "in": "path", "required": true, "schema": text}}
		}
		paths[path] = schema{"get": op}
	}
	id := schema{"type": []string{"string", "number", "null"}}
	version := schema{"type": "string", "const": "2.0"}
	defs["RPCRequest"] = object(schema{"jsonrpc": version, "method": text, "id": id, "params": schema{"type": "object"}, "x-tariboy-api": text}, "jsonrpc", "method")
	defs["RPCError"] = object(schema{"code": schema{"type": "integer"}, "message": text, "data": schema{}}, "code", "message")
	defs["RPCReply"] = schema{"oneOf": []schema{
		object(schema{"jsonrpc": version, "id": id, "result": schema{}}, "jsonrpc", "id", "result"),
		object(schema{"jsonrpc": version, "id": id, "error": ref("RPCError")}, "jsonrpc", "id", "error"),
	}}
	envelope := func(name string) schema {
		return schema{"oneOf": []schema{ref(name), {"type": "array", "items": ref(name), "minItems": 1, "maxItems": 32}}}
	}
	rpc := post("rpc", envelope("RPCRequest"), envelope("RPCReply"), 204, 400, 401, 403, 405, 413, 500, 503)
	rpc["x-tariboy-openrpc"] = "openrpc.json"
	rpc["description"] = "JSON-RPC 2.0. See openrpc.json for methods and results. Requests and replies are limited to 1 MiB."
	upgrade := func(desc string) schema {
		op := schema{"description": desc, "responses": responses(101, 400, 401, 403, 405, 426, 503)}
		if kind == 0 || kind == Legacy || kind == Public {
			op["description"] = desc + " On legacy and secure listeners use Bearer or a single-use ticket from POST /ws-ticket. Secure sockets also require mTLS."
			op["security"] = security
		}
		return op
	}
	paths["/rpc"] = schema{"post": rpc, "get": upgrade("WebSocket upgrade for JSON-RPC requests and notifications.")}
	term := upgrade("WebSocket upgrade. Binary terminal I/O, up to 64 KiB input per frame. Send text JSON with cols and rows to resize.")
	dim := schema{"type": "integer", "minimum": 1, "maximum": 65535}
	term["parameters"] = []schema{
		{"name": "id", "in": "query", "required": true, "schema": schema{"type": "string", "minLength": 1}},
		{"name": "run_id", "in": "query", "description": "Required with a thread ID, omitted with an iteration ID.", "schema": schema{"type": "string", "minLength": 1}},
		{"name": "cols", "in": "query", "required": true, "schema": dim},
		{"name": "rows", "in": "query", "required": true, "schema": dim},
	}
	paths["/terminal"] = schema{"get": term}
}
