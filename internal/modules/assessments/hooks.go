package assessments

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/alekzonder/tariboy/internal/modkit"
	"github.com/alekzonder/tariboy/internal/modproto"
	"github.com/alekzonder/tariboy/internal/modules/assessments/assessment"
)

func (m *Module) snapshot(ctx context.Context, body json.RawMessage) (any, error) {
	var req modproto.SnapshotRequest
	if err := json.Unmarshal(body, &req); err != nil || !filepath.IsAbs(req.Dir) {
		return nil, modkit.Error{Code: "bad_request", Msg: "snapshot directory must be absolute"}
	}
	return m.with(func(s *state) (any, error) {
		entries, err := os.ReadDir(req.Dir)
		if err != nil {
			return nil, err
		}
		if len(entries) != 0 {
			return nil, modkit.Error{Code: "bad_request", Msg: "snapshot directory must be empty"}
		}
		path := filepath.Join(req.Dir, assessment.DatabaseName)
		// SQLite accepts an existing empty file. Reserve a fresh, private target first.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
		if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
			return nil, errors.Join(err, os.Remove(path))
		}
		return struct {
			Path string `json:"path"`
		}{path}, nil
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
