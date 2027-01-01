// Package taskerr defines public diagnostics shared by ttasks and the provider.
package taskerr

import (
	"encoding/json"
	"fmt"
	"regexp"
)

type Diagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (d *Diagnostic) Error() string {
	if d.Hint == "" {
		return d.Message
	}
	return d.Message + "\nHint: " + d.Hint
}

// Data matches the operator CLI's JSON error envelope.
func (d *Diagnostic) Data() json.RawMessage {
	data, _ := json.Marshal(map[string]*Diagnostic{"error": d})
	return data
}

func Decode(data []byte) *Diagnostic {
	var envelope struct{ Error Diagnostic }
	if json.Unmarshal(data, &envelope) != nil || envelope.Error.Message == "" {
		return nil
	}
	return &envelope.Error
}

func Invalid(message, hint string) *Diagnostic {
	return &Diagnostic{Code: "tasks.invalid_input", Message: message, Hint: hint}
}

const prefix = "[A-Z][A-Z0-9]{0,31}"

var (
	queue = regexp.MustCompile("^" + prefix + "$")
	key   = regexp.MustCompile("^(" + prefix + ")-[1-9][0-9]{0,18}$")
)

func CheckQueue(action, value string) error {
	if value == "" && action != "create" && action != "owners" && action != "queue-create" && action != "queue-mode" {
		return nil
	}
	if queue.MatchString(value) {
		return nil
	}
	if match := key.FindStringSubmatch(value); match != nil && action == "create" {
		return Invalid(value+" is a task key. The first argument must be a queue prefix.",
			fmt.Sprintf("Use ttasks create %s 'Title' for a new task. For a subtask add --parent %s.", match[1], value))
	}
	return Invalid("Invalid queue prefix.", "Use 1–32 uppercase letters or digits, starting with a letter, e.g. DEV.")
}
