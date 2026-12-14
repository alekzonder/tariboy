package assessments

import (
	"context"
	"encoding/json"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
)

func (m *Module) snapshot(ctx context.Context, body json.RawMessage) (any, error) {
	dir, err := modkit.SnapshotDir(body)
	if err != nil {
		return nil, err
	}
	return m.with(func(s *state) (any, error) {
		return modkit.SnapshotDB(ctx, s.db, dir, assessment.DatabaseName)
	})
}

func (m *Module) nightly(ctx context.Context, req modproto.MaintenanceNightlyRequest) (modproto.MaintenanceNightlyResponse, error) {
	var resp modproto.MaintenanceNightlyResponse
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil {
		return resp, unavailable
	}
	resp.Deleted = map[string]int64{}
	result, err := m.current.db.ExecContext(ctx, "DELETE FROM assessments WHERE created_at < ?", modkit.FormatTime(req.Cutoff))
	if err == nil {
		var n int64
		if n, err = result.RowsAffected(); err == nil {
			resp.Deleted["assessments"] = n
		}
	}
	if err != nil {
		resp.Error = err.Error()
	}
	return resp, nil
}
