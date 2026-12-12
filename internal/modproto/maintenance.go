package modproto

import (
	"encoding/json"
	"errors"
	"time"
)

// MaintenanceNightlyTimeout bounds one provider's maintenance.nightly call.
const MaintenanceNightlyTimeout = 5 * time.Minute

// MaintenanceNightlyRequest carries the core's general retention policy and cutoff.
type MaintenanceNightlyRequest struct {
	RetentionDays int       `json:"retention_days"`
	Cutoff        time.Time `json:"cutoff"`
}

// MaintenanceNightlyResponse includes committed counts even when a later step fails.
type MaintenanceNightlyResponse struct {
	Deleted map[string]int64 `json:"deleted"`
	Error   string           `json:"error,omitempty"`
}

// UnmarshalJSON distinguishes a null count from a committed zero.
func (r *MaintenanceNightlyResponse) UnmarshalJSON(data []byte) error {
	var wire struct {
		Deleted map[string]*int64 `json:"deleted"`
		Error   string            `json:"error"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Deleted == nil {
		return errors.New("missing nightly deletion counts")
	}
	deleted := make(map[string]int64, len(wire.Deleted))
	for category, n := range wire.Deleted {
		if n == nil {
			return errors.New("null nightly deletion count")
		}
		deleted[category] = *n
	}
	*r = MaintenanceNightlyResponse{Deleted: deleted, Error: wire.Error}
	return nil
}
