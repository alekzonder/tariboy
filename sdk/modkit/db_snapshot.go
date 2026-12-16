package modkit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// SnapshotDir validates a data.snapshot request before the module admits work.
func SnapshotDir(body json.RawMessage) (string, error) {
	var req modproto.SnapshotRequest
	if err := json.Unmarshal(body, &req); err != nil || !filepath.IsAbs(req.Dir) {
		return "", Error{Code: "bad_request", Msg: "snapshot directory must be absolute"}
	}
	return req.Dir, nil
}

// SnapshotDB writes a private SQLite copy to the empty directory returned by
// SnapshotDir. The module supplies its database filename and keeps db open.
func SnapshotDB(ctx context.Context, db *sql.DB, dir, filename string) (any, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, Error{Code: "bad_request", Msg: "snapshot directory must be empty"}
	}
	path := filepath.Join(dir, filename)
	// SQLite accepts an existing empty file. Reserve a fresh, private target first.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	return struct {
		Path string `json:"path"`
	}{path}, nil
}
