package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
)

const (
	PermEventsPublishPrefix   = "events.publish:"
	PermEventsSubscribePrefix = "events.subscribe:"
	MaxPublishEventBody       = 64 << 10
	CodeEventConflict         = "event_id_conflict"
)

// EventDeclaration describes one public event payload.
type EventDeclaration struct {
	Type    string         `json:"type"`
	Version int            `json:"version"`
	Schema  map[string]any `json:"schema"`
}

// PublishEventRequest uses a stable ID allocated by the publisher.
type PublishEventRequest struct {
	ID   string         `json:"id"`
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

// PublishEventResponse acknowledges the original append, including on retry.
type PublishEventResponse struct {
	Seq int64 `json:"seq"`
}

// EventObject preserves exact numbers and rejects ambiguous JSON.
func EventObject(raw []byte) map[string]any {
	// Delivery wraps data in the response, result, events array and event row.
	return eventObject(raw, 4)
}

func eventObject(raw []byte, depth int) map[string]any {
	if !ValidUnicodeJSON(raw) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, ok := DecodeUniqueValue(dec, depth)
	if !ok {
		return nil
	}
	data, _ := value.(map[string]any)
	return data
}

// UnmarshalJSON preserves schema constants that float64 cannot represent.
func (d *EventDeclaration) UnmarshalJSON(raw []byte) error {
	fields := ExactJSONFields(raw, "type", "version", "schema")
	d.Schema = eventObject(fields["schema"], 0)
	if d.Schema == nil || json.Unmarshal(fields["type"], &d.Type) != nil || json.Unmarshal(fields["version"], &d.Version) != nil {
		return errors.New("invalid public event declaration")
	}
	return nil
}
