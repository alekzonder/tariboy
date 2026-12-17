package tasksmodule

import (
	"context"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func (m *Module) nightly(ctx context.Context, req modproto.MaintenanceNightlyRequest) (modproto.MaintenanceNightlyResponse, error) {
	deleted, err := m.cfg.Nightly(ctx, req.Cutoff)
	if deleted == nil {
		deleted = map[string]int64{}
	}
	resp := modproto.MaintenanceNightlyResponse{Deleted: deleted}
	if err != nil {
		// Returning a hook error would discard counts from committed categories.
		resp.Error = err.Error()
	}
	return resp, nil
}
