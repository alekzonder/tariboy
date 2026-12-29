package transport

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"mime"
	"net/http"

	"github.com/alekzonder/tariboy/next/libs/logkit/telemetry"
)

type telemetryPolicy struct {
	telemetry.Policy
	Instance string `json:"instance"`
}

func (s *Server) serveTelemetry(w http.ResponseWriter, q *http.Request, id string, check func() bool) {
	c := s.access.Settings
	if s.access.Kind == Admin || s.access.Recovery || c == nil {
		http.NotFound(w, q)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if q.URL.RawQuery != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Bind a batch to both the daemon generation and the authenticated operator.
	instance := c.Identity.Instance + "." + base64.RawURLEncoding.EncodeToString([]byte(id))
	policy := c.Telemetry.Policy()
	switch q.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(telemetryPolicy{policy, instance})
		return
	case http.MethodPost:
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !policy.Logs && !policy.Tracing {
		http.NotFound(w, q)
		return
	}
	if !c.incoming.take(id, 600) {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if len(q.Header.Values("X-Tariboy-Instance")) != 1 || q.Header.Get("X-Tariboy-Instance") != instance {
		w.WriteHeader(http.StatusConflict)
		return
	}
	if typ, _, err := mime.ParseMediaType(q.Header.Get("Content-Type")); err != nil || typ != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, q.Body, 64<<10))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if q.Context().Err() != nil || !check() {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if c.Telemetry.Ingest(data, "operator") != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func telemetryOperations(paths schema) {
	text := schema{"type": "string"}
	boolean := schema{"type": "boolean"}
	policy := object(schema{"tracing": boolean, "logs": boolean, "log_level": text, "instance": text}, "tracing", "logs", "instance")
	get := responses(401, 403, 404, 503)
	get["200"] = schema{"description": "Current client policy", "content": content(policy)}
	paths["/telemetry"] = schema{
		"get": schema{"operationId": "telemetryPolicy", "responses": get},
		"post": schema{"operationId": "submitTelemetry",
			"parameters":  []schema{{"name": "X-Tariboy-Instance", "in": "header", "required": true, "schema": text}},
			"requestBody": schema{"required": true, "description": "Up to 64 KiB of finished spans and logs from the operator client catalog.", "content": content(schema{"type": "array", "minItems": 1, "maxItems": 64, "items": schema{"type": "object"}})},
			"responses":   responses(204, 400, 401, 403, 404, 409, 413, 415, 429, 503)},
	}
}
