package modproto

import "time"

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
