package tasksmodule

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestMaintenanceNightlyTotalFailure(t *testing.T) {
	t.Parallel()
	m := New(Config{
		Version: "0.200.0", Prepare: &Preparer{}, RemoveCheck: &RemovalChecker{},
		Nightly: func(context.Context, time.Time) (map[string]int64, error) {
			return nil, errors.New("writer unavailable")
		},
	})
	req := modproto.MaintenanceNightlyRequest{RetentionDays: 31, Cutoff: time.Now().UTC()}
	code, out := hookCall(t, m.Handler(), modproto.HookMaintenanceNightly, req)
	result, _ := out["result"].(map[string]any)
	deleted, _ := result["deleted"].(map[string]any)
	if code != http.StatusOK || deleted == nil || len(deleted) != 0 || result["error"] != "writer unavailable" {
		t.Fatalf("nightly = %d %v, want an empty deletion map and the cleanup error", code, out)
	}
}
