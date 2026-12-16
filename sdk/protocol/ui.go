package protocol

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	PermUIDisplay  = "ui.display"
	UIVersion      = 1
	UISlotPage     = "page"
	UISlotAgent    = "agent"
	UISlotSettings = "settings"
)

// UI is the declarative, text-only interface of a module.
type UI struct {
	Version int        `json:"version"`
	Screens []UIScreen `json:"screens"`
}

type UIScreen struct {
	ID          string     `json:"id"`
	Slot        string     `json:"slot"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Actions     []UIAction `json:"actions"`
}

// UIAction invokes one visible operator command returning UIResult.
// On agent screens the host supplies the required agent argument.
type UIAction struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	Command string    `json:"command"`
	Fields  []UIField `json:"fields,omitempty"`
}

type UIField struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Required bool   `json:"required,omitempty"`
}

type UIResult struct {
	Message string   `json:"message"`
	Items   []UIItem `json:"items,omitempty"`
}

type UIItem struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

func decodeUIObject(data []byte, out any, keys ...string) error {
	if ExactJSONFields(data, keys...) == nil {
		return errors.New("invalid UI fields")
	}
	return json.Unmarshal(data, out)
}

func (s *UIScreen) UnmarshalJSON(data []byte) error {
	type screen UIScreen
	return decodeUIObject(data, (*screen)(s), "id", "slot", "title", "description", "actions")
}

func (a *UIAction) UnmarshalJSON(data []byte) error {
	type action UIAction
	return decodeUIObject(data, (*action)(a), "id", "label", "command", "fields")
}

func (f *UIField) UnmarshalJSON(data []byte) error {
	type field UIField
	return decodeUIObject(data, (*field)(f), "name", "label", "required")
}

// ValidUIText checks single-line display text in UTF-8 bytes.
func ValidUIText(s string, limit int) bool {
	return len(s) <= limit && utf8.ValidString(s) && strings.TrimSpace(s) != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (item *UIItem) UnmarshalJSON(data []byte) error {
	type pair UIItem
	if len(ExactJSONFields(data, "label", "value")) != 2 || json.Unmarshal(data, (*pair)(item)) != nil ||
		!ValidUIText(item.Label, 128) || item.Value != "" && !ValidUIText(item.Value, 4096) {
		return errors.New("invalid UI item")
	}
	return nil
}

// DecodeUIResult checks the result object after the host unwraps the response.
func DecodeUIResult(data []byte) (UIResult, error) {
	var result UIResult
	if len(data) > 64<<10 || !utf8.Valid(data) || !json.Valid(data) || decodeUIObject(data, &result, "message", "items") != nil ||
		!ValidUIText(result.Message, 4096) || len(result.Items) > 32 {
		return UIResult{}, errors.New("invalid UI result")
	}
	return result, nil
}
